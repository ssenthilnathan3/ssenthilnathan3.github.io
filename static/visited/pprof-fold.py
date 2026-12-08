"""Convert `go tool pprof -raw` CPU output on stdin to FlameGraph stacks."""
import collections
import re
import sys


def main():
    section = None
    samples = []
    frames = collections.defaultdict(list)
    location = None
    for line in sys.stdin:
        if line.startswith("Samples:"):
            section = "samples"
        elif line.startswith("Locations"):
            section = "locations"
        elif line.startswith("Mappings"):
            break
        elif section == "samples":
            match = re.fullmatch(r"\s*(\d+)\s+\d+:\s*([\d ]+)\s*", line)
            if match:
                samples.append((int(match[1]), match[2].split()))
        elif section == "locations":
            match = re.match(r"\s*(\d+):\s+(0x[\da-f]+)(?:\s+M=\S+)?\s*(.*)", line)
            if match:
                location = match[1]
                frames[location].append(match[3].split()[0] if match[3] else match[2])
            elif line.startswith(" ") and line.strip():
                frames[location].append(line.split()[0])  # Inlined caller

    if not samples or not frames:
        sys.exit("expected a raw Go CPU profile with location records")
    stacks = collections.Counter()
    for count, locations in samples:
        leaf_first = [name for location in locations for name in frames[location]]
        stacks[";".join(reversed(leaf_first))] += count
    for stack, count in sorted(stacks.items()):
        print(stack, count)


if __name__ == "__main__":
    main()
