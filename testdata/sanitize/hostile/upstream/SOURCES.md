# Upstream hostile corpora

Vendored unmodified from the repositories below, each pinned to a commit.
Update by hand: fetch the new commit, replace the files, change the SHA here,
and review the diff. A test run never fetches anything.

| Directory | Source | Commit | License | What it is |
|---|---|---|---|---|
| `h5sc/` | [cure53/H5SC](https://github.com/cure53/H5SC) `vectors.txt` | `1b796a63b5ad8ca4734c52ed9cbe1035eb6f494b` | MPL-2.0 | The HTML5 Security Cheatsheet vectors, in one file |
| `httpleaks/` | [cure53/HTTPLeaks](https://github.com/cure53/HTTPLeaks) `leak.html` | `21b147cddb6f00c3178a2e191c28c97a3475afb3` | BSD-2-Clause | Every HTML construct that makes a browser issue a request; the tracking-pixel and remote-load list for P3 |
| `dompurify/` | [cure53/DOMPurify](https://github.com/cure53/DOMPurify) `test/test-suite.js` | `c88b45ee28df64abdf8754ccf22ea9ea7939a1e6` | Apache-2.0 | Payload and expected-output pairs from a sanitizer's own tests |

Not vendored, because their terms do not allow it: PortSwigger's
[XSS cheat sheet data](https://github.com/PortSwigger/xss-cheatsheet-data)
(no license; the repository asks that it not be reused in derivative cheat
sheets).
