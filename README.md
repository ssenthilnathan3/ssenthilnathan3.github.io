# Site notes

Build with Hugo 0.120.0 (the version used by the Pages workflow).

In blog posts, use a fenced `mermaid` block to render diagrams. Add
`{caption="A short description"}` on the opening fence for a caption, and
include `accTitle` and `accDescr` in the diagram for screen readers. The viewer
follows the site's theme and retains the diagram source if rendering is
unavailable.

For older Hugo previews or diagrams that must work offline, use the paired
`mermaid` shortcode. Pass `image="name"` and `alt="description"` and add
`diagrams/name-light.svg` and `diagrams/name-dark.svg` to the post bundle.
The Sonic post uses this path, so both diagrams render without any script or CDN.

The Sonic post is generated from the standalone Sonic project. From that
project, run `python3 tools/sync_hugo.py --site ../ssenthilnathan3.github.io`
to refresh the article, its embedded comparison, and its downloadable artifacts.
