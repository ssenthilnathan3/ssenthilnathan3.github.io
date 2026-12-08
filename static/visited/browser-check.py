"""Read paint output for a fixed, synthetic link in fresh browser profiles."""
import argparse
import io
import json
import sqlite3
import subprocess
import sys
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


class Page(BaseHTTPRequestHandler):
    def do_GET(self):
        target = (self.server.named_target if self.headers["Host"] in self.server.domains
                  else self.server.target)
        body = "<p>Destination</p>" if self.path == "/target" else f"""
        <style>
          body {{ margin: 0; background: white }}
          a {{ display: block; width: 160px; height: 80px; }}
          a:link {{ background-color: rgb(0, 0, 255) }}
          a:visited {{ background-color: rgb(128, 0, 128) }}
        </style>
        <a id="link" href="{target}">Destination</a>
        """
        self.send_response(200)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(body.encode())

    def log_message(self, *_args):
        pass


def color(image):
    from PIL import Image

    rgb = Image.open(io.BytesIO(image)).convert("RGB").getpixel((100, 50))
    return {(0, 0, 255): "blue", (128, 0, 128): "purple"}.get(rgb, str(rgb))


def actions(a, b, self_page, restart):
    if restart:
        return [("a_restart", a), ("b_restart", b)]
    return [("a_before", a), ("click", None), ("a_after", a),
            ("b_after", b), ("self_after", self_page)]


def chromium(binary, profile, steps, rules):
    from playwright.sync_api import sync_playwright

    with sync_playwright() as playwright:
        context = playwright.chromium.launch_persistent_context(
            profile, executable_path=binary, viewport={"width": 320, "height": 240},
            args=["--no-proxy-server", "--host-resolver-rules=" + rules],
        )
        page = context.pages[0]
        result = {}
        for name, address in steps:
            if name == "click":
                page.locator("#link").click()
                page.wait_for_url("**/target")
            else:
                page.goto(address)
                page.wait_for_timeout(500)
                result[name] = color(page.screenshot())
        version = context.new_cdp_session(page).send("Browser.getVersion")["product"].split("/")[1]
        if "a_before" in result:
            # Chromium 136's HistoryBackend has a ten-second commit timer.
            page.wait_for_timeout(12000)
        context.close()
    if "a_before" in result:
        database = (profile / "Default" / "History").resolve().as_uri()
        with sqlite3.connect(database + "?mode=ro", uri=True) as db:
            result["partition_rows"] = db.execute("SELECT count(*) FROM visited_links").fetchone()[0]
    return version, result


def firefox(binary, driver, profile, steps):
    from selenium import webdriver
    from selenium.webdriver.firefox.options import Options
    from selenium.webdriver.firefox.service import Service

    options = Options()
    options.binary_location = binary
    for arg in ("-headless", "-profile", str(profile)):
        options.add_argument(arg)
    options.set_preference("network.proxy.type", 0)
    with webdriver.Firefox(service=Service(driver), options=options) as browser:
        result = {}
        for name, address in steps:
            if name == "click":
                browser.find_element("id", "link").click()
                assert browser.current_url.endswith("/target")
            else:
                browser.get(address)
                time.sleep(0.5)
                result[name] = color(browser.get_screenshot_as_png())
        return browser.capabilities["browserVersion"], result


def webkit_child(profile, steps):
    import gi

    gi.require_foreign("cairo")
    gi.require_version("Gtk", "3.0")
    gi.require_version("WebKit2", "4.0")
    from gi.repository import GLib, Gtk, WebKit2

    data = WebKit2.WebsiteDataManager(
        base_data_directory=str(profile / "data"), base_cache_directory=str(profile / "cache")
    )
    data.set_network_proxy_settings(WebKit2.NetworkProxyMode.NO_PROXY, None)
    context = WebKit2.WebContext.new_with_website_data_manager(data)
    view = WebKit2.WebView.new_with_context(context)
    window = Gtk.Window()
    window.set_default_size(320, 240)
    window.add(view)
    window.show_all()
    results = {}
    todo = iter(steps)

    def advance():
        nonlocal name
        name, address = next(todo, (None, None))
        if name is None:
            Gtk.main_quit()
        elif name == "click":
            view.evaluate_javascript("document.getElementById('link').click()", -1,
                                     None, None, None, None, None)
        else:
            view.load_uri(address)
        return False

    def snapshot_finished(source, result, _data):
        surface = source.get_snapshot_finish(result)
        surface.flush()
        offset = 50 * surface.get_stride() + 100 * 4
        pixel = int.from_bytes(surface.get_data()[offset:offset + 4], sys.byteorder)
        results[name] = {0x0000FF: "blue", 0x800080: "purple"}.get(
            pixel & 0xFFFFFF, f"#{pixel & 0xFFFFFF:06x}"
        )
        advance()

    def capture():
        if name == "click":
            if not view.get_uri().endswith("/target"):
                raise RuntimeError("WebKit link navigation failed")
            return advance()
        view.get_snapshot(WebKit2.SnapshotRegion.VISIBLE, WebKit2.SnapshotOptions.NONE,
                          None, snapshot_finished, None)
        return False

    name = None
    view.connect("load-changed", lambda _view, event:
                 GLib.timeout_add(500, capture) if event == WebKit2.LoadEvent.FINISHED else None)
    GLib.idle_add(advance)
    Gtk.main()
    version = ".".join(str(part()) for part in (
        WebKit2.get_major_version, WebKit2.get_minor_version, WebKit2.get_micro_version
    ))
    print(json.dumps([version, results]))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--chromium", help="path to the full Chrome or Chromium binary")
    parser.add_argument("--firefox", help="path to Firefox")
    parser.add_argument("--geckodriver", help="path to geckodriver")
    parser.add_argument("--webkit", action="store_true", help="check system WebKitGTK with Xvfb")
    parser.add_argument("--webkit-child", nargs=2, help=argparse.SUPPRESS)
    args = parser.parse_args()
    if args.webkit_child:
        profile, steps = args.webkit_child
        webkit_child(Path(profile), json.loads(steps))
        return

    if not (args.chromium or args.firefox or args.webkit):
        parser.error("select at least one browser")
    if args.firefox and not args.geckodriver:
        parser.error("--firefox requires --geckodriver")
    servers = [ThreadingHTTPServer((f"127.0.0.{i}", 0), Page) for i in (1, 2, 3)]
    addresses = [f"{host}:{port}" for host, port in (server.server_address for server in servers)]
    sites = ["http://" + address for address in addresses]
    domains = ("example.com", "example.net", "example.org")
    named_sites = ["http://" + domain for domain in domains]
    rules = ", ".join(f"MAP {domain}:80 {address}" for domain, address in zip(domains, addresses))
    for server in servers:
        server.target = sites[2] + "/target"
        server.domains = domains
        server.named_target = named_sites[2] + "/target"
        threading.Thread(target=server.serve_forever, daemon=True).start()

    def webkit(profile, steps):
        output = subprocess.check_output([
            "xvfb-run", "-a", "-e", "/dev/stderr", "env", "GDK_BACKEND=x11",
            "/usr/bin/python3", str(Path(__file__).resolve()),
            "--webkit-child", str(profile), json.dumps(steps),
        ], timeout=45, text=True)
        try:
            return json.loads(output.strip().splitlines()[-1])
        except (IndexError, json.JSONDecodeError) as exc:
            raise RuntimeError(f"WebKitGTK returned no measurement: {output!r}") from exc

    browsers = []
    if args.chromium:
        browsers.append(("Chromium", named_sites, lambda p, s: chromium(args.chromium, p, s, rules)))
    if args.firefox:
        browsers.append(("Firefox", sites, lambda p, s: firefox(args.firefox, args.geckodriver, p, s)))
    if args.webkit:
        browsers.append(("WebKitGTK", sites, webkit))
    for engine, sites, run in browsers:
        with tempfile.TemporaryDirectory() as directory:
            profile = Path(directory)
            pages = (sites[0] + "/", sites[1] + "/", sites[2] + "/self")
            version, before = run(profile, actions(*pages, restart=False))
            _, after = run(profile, actions(*pages, restart=True))
            print(json.dumps({"engine": engine, "version": version, **before, **after}), flush=True)


if __name__ == "__main__":
    main()
