"""CI helper: null-guard pageError.location in the Playwright Node.js driver.

Firefox extension errors fire Page.uncaughtException with no location field.
Playwright's FFPage._onUncaughtError crashes Node.js accessing
pageError.location.url when location is undefined.

Playwright ships coreBundle.js as a regular file inside the package; we patch
it before PyInstaller bundles it.  Three properties are guarded:

  url:    pageError.location.url,          -> url:    (pageError.location||{}).url,
  line:   pageError.location.lineNumber,   -> line:   (pageError.location||{}).lineNumber,
  column: pageError.location.columnNumber, -> column: (pageError.location||{}).columnNumber,
"""
import os
import sys

try:
    import playwright as _pw
except ImportError:
    print("playwright not installed — skipping patch", flush=True)
    sys.exit(0)

pkg_dir = os.path.dirname(_pw.__file__)

bundle = os.path.join(pkg_dir, "driver", "package", "lib", "coreBundle.js")
if not os.path.exists(bundle):
    print(f"coreBundle.js not found: {bundle}", flush=True)
    sys.exit(0)

with open(bundle, "r", encoding="utf-8", errors="replace") as f:
    content = f.read()

GUARD = "(pageError.location||{url:''}).url"
if GUARD in content:
    print("coreBundle.js already patched", flush=True)
    sys.exit(0)

patched = (content
           # with-space variants (minified differently across playwright versions)
           # Fallback objects provide typed defaults so the schema dispatcher
           # (tString / tNumber validators) doesn't throw on undefined values.
           .replace("url: pageError.location.url,",
                    "url: (pageError.location||{url:''}).url,")
           .replace("line: pageError.location.lineNumber,",
                    "line: (pageError.location||{lineNumber:0}).lineNumber,")
           # column is the last property — no trailing comma
           .replace("column: pageError.location.columnNumber",
                    "column: (pageError.location||{columnNumber:0}).columnNumber")
           # no-space variants
           .replace("url:pageError.location.url,",
                    "url:(pageError.location||{url:''}).url,")
           .replace("line:pageError.location.lineNumber,",
                    "line:(pageError.location||{lineNumber:0}).lineNumber,")
           .replace("column:pageError.location.columnNumber",
                    "column:(pageError.location||{columnNumber:0}).columnNumber"))

if patched == content:
    print(f"WARNING: coreBundle.js patterns not found in {bundle}", flush=True)
    sys.exit(0)

with open(bundle, "w", encoding="utf-8") as f:
    f.write(patched)
print(f"coreBundle.js patched: {bundle}", flush=True)
