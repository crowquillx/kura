#!/usr/bin/env python3
"""Parses api/openapi.yaml with a strict YAML parser (PyYAML).

  scripts/check-openapi.py [--require] [FILE]

Go's standard library has no YAML parser and Kura adds no dependency for
one, so the full parse lives here; api/openapi_test.go holds a narrower
line check that runs with `go test`. PyYAML already refuses a plain scalar
that contains ": ", the defect this check exists for. On top of that a key
repeated in one mapping is an error (PyYAML alone keeps the last one).

Without PyYAML the check is skipped with exit code 0, or fails with exit
code 2 under --require, which is how CI runs it.
"""
import os
import sys


def main(argv):
    args = [a for a in argv[1:] if a != "--require"]
    require = "--require" in argv[1:]
    here = os.path.dirname(os.path.abspath(__file__))
    path = args[0] if args else os.path.join(here, "..", "api", "openapi.yaml")
    try:
        import yaml
    except ImportError:
        print("check-openapi: PyYAML is not installed; the strict parse was NOT run", file=sys.stderr)
        return 2 if require else 0

    class Loader(yaml.SafeLoader):
        pass

    def mapping(loader, node, deep=False):
        seen = set()
        for key_node, _ in node.value:
            key = loader.construct_object(key_node, deep=deep)
            if key in seen:
                raise yaml.constructor.ConstructorError(
                    "while constructing a mapping", node.start_mark,
                    "found the key %r twice" % (key,), key_node.start_mark)
            seen.add(key)
        return yaml.SafeLoader.construct_mapping(loader, node, deep=deep)

    Loader.add_constructor(yaml.resolver.BaseResolver.DEFAULT_MAPPING_TAG, mapping)

    try:
        with open(path, encoding="utf-8") as f:
            doc = yaml.load(f, Loader=Loader)
    except yaml.YAMLError as err:
        print("check-openapi: %s is not valid YAML:\n%s" % (path, err), file=sys.stderr)
        return 1
    if not isinstance(doc, dict) or not isinstance(doc.get("paths"), dict) or "openapi" not in doc:
        print("check-openapi: %s has no `openapi` or `paths` at the top level" % path, file=sys.stderr)
        return 1
    operations = sum(1 for item in doc["paths"].values() for method in item
                     if method in ("get", "put", "post", "delete", "patch", "head", "options"))
    print("check-openapi: %s parses strictly: %d paths, %d operations" % (os.path.relpath(path), len(doc["paths"]), operations))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
