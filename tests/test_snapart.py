"""Suite de pruebas para snapart (sólo stdlib, sin red)."""
from __future__ import annotations

import importlib.machinery
import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.request
import zipfile
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
CLI = REPO / "snapart"


def load_snapart_module(store: Path):
    os.environ["SNAPSTORE"] = str(store)
    loader = importlib.machinery.SourceFileLoader("snapart_mod", str(CLI))
    spec = importlib.util.spec_from_loader(loader.name, loader)
    mod = importlib.util.module_from_spec(spec)
    loader.exec_module(mod)
    return mod


def run_cli(store: Path, *args: str, check: bool = True) -> subprocess.CompletedProcess:
    env = os.environ.copy()
    env["SNAPSTORE"] = str(store)
    env["PYTHONUTF8"] = "1"
    return subprocess.run(
        [sys.executable, str(CLI), *args],
        env=env,
        capture_output=True,
        text=True,
        encoding="utf-8",
        check=check,
    )


class SnapartTestCase(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="snapart-test-"))
        self.store = self.tmp / "store"
        self.site = self.tmp / "site"
        (self.site / "sub").mkdir(parents=True)
        (self.site / "index.html").write_text("<h1>Inicio</h1>", encoding="utf-8")
        (self.site / "about.html").write_text("<p>Acerca</p>", encoding="utf-8")
        (self.site / "sub" / "index.html").write_text("<p>Subindice</p>", encoding="utf-8")
        (self.site / "sub" / "page.html").write_text("<p>Pagina</p>", encoding="utf-8")

    def tearDown(self):
        shutil.rmtree(self.tmp, ignore_errors=True)

    def test_create_dedupe_keeps_disk_metadata(self):
        r1 = run_cli(self.store, "create", "https://example.com/guia/intro", "--kind", "site", "--from-dir", str(self.site))
        self.assertIn("✓", r1.stdout)
        idx1 = json.loads((self.store / "index.json").read_text(encoding="utf-8"))["artifacts"]
        self.assertEqual(len(idx1), 1)
        art = idx1[0]
        obj = self.store / "objects" / art["id"][:2] / f"{art['id']}.snap"
        self.assertEqual(art["packed_bytes"], obj.stat().st_size)

        time.sleep(1.1)
        r2 = run_cli(self.store, "create", "https://example.com/guia/intro", "--kind", "site", "--from-dir", str(self.site))
        self.assertIn("ya existía", r2.stdout)
        idx2 = json.loads((self.store / "index.json").read_text(encoding="utf-8"))["artifacts"]
        self.assertEqual(len(idx2), 1)
        self.assertEqual(idx2[0]["created"], art["created"])
        self.assertEqual(idx2[0]["packed_bytes"], art["packed_bytes"])
        self.assertEqual(idx2[0]["pack_sha256"], art["pack_sha256"])

        # Resolver por URL completa (host + path) y por prefijo
        r_show_url = run_cli(self.store, "show", "https://example.com/guia/intro")
        self.assertIn(art["id"], r_show_url.stdout)
        r_show_pfx = run_cli(self.store, "show", art["id"][:8])
        self.assertIn(art["id"], r_show_pfx.stdout)

    def test_zip_slip_blocked_in_get_and_verify(self):
        evil_snap = self.tmp / "evil.snap"
        manifest = {
            "schema": "snapart/1",
            "id_algo": "content-v1",
            "kind": "page",
            "url": "https://evil.example/",
            "entry": "index.html",
            "created": "2026-01-01T00:00:00+00:00",
            "files": [{"path": "../escaped.txt", "bytes": 4, "sha256": "0" * 64}],
            "files_count": 1,
            "total_bytes": 4,
            "id": "a" * 64,
        }
        with zipfile.ZipFile(evil_snap, "w") as zf:
            zf.writestr("manifest.json", json.dumps(manifest))
            zf.writestr("../escaped.txt", b"pwn!")

        out_dir = self.tmp / "out"
        res = run_cli(self.store, "get", str(evil_snap), str(out_dir), check=False)
        self.assertNotEqual(res.returncode, 0)
        self.assertIn("ruta insegura", res.stderr)
        self.assertFalse((self.tmp / "escaped.txt").exists())

        vres = run_cli(self.store, "verify", str(evil_snap), check=False)
        self.assertNotEqual(vres.returncode, 0)
        self.assertIn("ruta insegura", vres.stdout)

    def test_get_handles_explicit_directory_entries(self):
        snap = self.tmp / "withdirs.snap"
        body = b"<h1>ok</h1>"
        mod = load_snapart_module(self.store)
        manifest = {
            "schema": "snapart/1",
            "id_algo": "content-v1",
            "kind": "site",
            "url": "https://example.com/",
            "entry": "sub/index.html",
            "created": "2026-01-01T00:00:00+00:00",
            "files": [{"path": "sub/index.html", "bytes": len(body), "sha256": mod.sha256_bytes(body)}],
            "files_count": 1,
            "total_bytes": len(body),
        }
        manifest["id"] = mod.content_id(manifest)
        with zipfile.ZipFile(snap, "w") as zf:
            zf.writestr("manifest.json", json.dumps(manifest))
            zf.writestr("sub/", b"")
            zf.writestr("sub/index.html", body)

        vres = run_cli(self.store, "verify", str(snap))
        self.assertIn("1/1 correctos", vres.stdout)
        out_dir = self.tmp / "extracted"
        run_cli(self.store, "get", str(snap), str(out_dir))
        self.assertEqual((out_dir / "sub" / "index.html").read_bytes(), body)

    def test_verify_detects_extra_files_and_renamed_store_object(self):
        run_cli(self.store, "create", "https://example.com/", "--kind", "site", "--from-dir", str(self.site))
        art_id = json.loads((self.store / "index.json").read_text(encoding="utf-8"))["artifacts"][0]["id"]
        obj = self.store / "objects" / art_id[:2] / f"{art_id}.snap"

        # 1) Copia suelta renombrada fuera del store -> válida
        standalone = self.tmp / "mi-copia.snap"
        shutil.copy2(obj, standalone)
        self.assertEqual(run_cli(self.store, "verify", str(standalone)).returncode, 0)

        # 2) Inyectar fichero extra en la copia -> falla verify
        with zipfile.ZipFile(standalone, "a") as zf:
            zf.writestr("oculto.txt", b"inyectado")
        res_extra = run_cli(self.store, "verify", str(standalone), check=False)
        self.assertNotEqual(res_extra.returncode, 0)
        self.assertIn("no declarados", res_extra.stdout)

        # 3) Objeto renombrado dentro de objects/ -> falla verify all
        fake_id = ("0" if art_id[0] != "0" else "1") + art_id[1:]
        bad_obj = self.store / "objects" / fake_id[:2] / f"{fake_id}.snap"
        bad_obj.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(obj, bad_obj)
        res_all = run_cli(self.store, "verify", "all", check=False)
        self.assertNotEqual(res_all.returncode, 0)
        self.assertIn("nombre del fichero no coincide", res_all.stdout)

    def test_serve_routing_head_and_xss_escape(self):
        xss_url = 'https://example.com/?x=<script>alert(1)</script>'
        run_cli(self.store, "create", xss_url, "--kind", "site", "--from-dir", str(self.site))
        art_id = json.loads((self.store / "index.json").read_text(encoding="utf-8"))["artifacts"][0]["id"]
        obj = self.store / "objects" / art_id[:2] / f"{art_id}.snap"

        mod = load_snapart_module(self.store)
        from http.server import ThreadingHTTPServer
        httpd = ThreadingHTTPServer(("127.0.0.1", 0), mod.make_handler(obj, "", quiet=True))
        port = httpd.server_address[1]
        threading.Thread(target=httpd.serve_forever, daemon=True).start()
        base = f"http://127.0.0.1:{port}"
        try:
            # Raíz, sub/index.html, extensión implícita .html
            self.assertIn(b"Inicio", urllib.request.urlopen(base + "/").read())
            self.assertIn(b"Subindice", urllib.request.urlopen(base + "/sub").read())
            self.assertIn(b"Acerca", urllib.request.urlopen(base + "/about").read())

            # /about.png NO debe caer a about.html -> debe dar 404 y escapar XSS en listado
            with self.assertRaises(urllib.error.HTTPError) as ctx:
                urllib.request.urlopen(base + "/about.png")
            self.assertEqual(ctx.exception.code, 404)
            body_404 = ctx.exception.read().decode("utf-8")
            ctx.exception.close()
            self.assertNotIn("<script>alert(1)</script>", body_404)
            self.assertIn("&lt;script&gt;alert(1)&lt;/script&gt;", body_404)

            # HEAD sobre / y sobre /__snapart/manifest.json
            req = urllib.request.Request(base + "/", method="HEAD")
            with urllib.request.urlopen(req) as resp:
                self.assertEqual(resp.status, 200)
                self.assertIn("text/html", resp.headers["Content-Type"])
            req_m = urllib.request.Request(base + "/__snapart/manifest.json", method="HEAD")
            with urllib.request.urlopen(req_m) as resp:
                self.assertEqual(resp.status, 200)
                self.assertIn("application/json", resp.headers["Content-Type"])
        finally:
            httpd.shutdown()
            httpd.server_close()

    def test_view_python_mode(self):
        run_cli(self.store, "create", "https://example.com/", "--kind", "site", "--from-dir", str(self.site))
        art_id = json.loads((self.store / "index.json").read_text(encoding="utf-8"))["artifacts"][0]["id"]
        env = os.environ.copy()
        env["SNAPSTORE"] = str(self.store)
        proc = subprocess.Popen(
            [sys.executable, str(CLI), "view", art_id[:8], "--python", "--port", "0"],
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )
        try:
            line = proc.stdout.readline().strip()
            self.assertIn("http://127.0.0.1:", line)
            url = line.split(" en ")[-1].rstrip("/")
            self.assertIn(b"Inicio", urllib.request.urlopen(url + "/").read())
            self.assertIn(b"Acerca", urllib.request.urlopen(url + "/about").read())
            meta = json.loads(urllib.request.urlopen(url + "/__snapart/manifest.json").read())
            self.assertEqual(meta["id"], art_id)
            with self.assertRaises(urllib.error.HTTPError) as ctx:
                urllib.request.urlopen(url + "/about.png")
            self.assertEqual(ctx.exception.code, 404)
            ctx.exception.close()
        finally:
            proc.terminate()
            proc.wait(timeout=5)
            proc.stdout.close()
            proc.stderr.close()

    def test_gc_and_rm_clean_empty_dirs_and_refs(self):
        run_cli(self.store, "create", "https://example.com/doc", "--kind", "site", "--from-dir", str(self.site))
        idx = json.loads((self.store / "index.json").read_text(encoding="utf-8"))["artifacts"]
        id1 = idx[0]["id"]

        # Segunda versión distinta
        time.sleep(1.1)
        (self.site / "index.html").write_text("<h1>Inicio v2</h1>", encoding="utf-8")
        run_cli(self.store, "create", "https://example.com/doc", "--kind", "site", "--from-dir", str(self.site))
        idx = json.loads((self.store / "index.json").read_text(encoding="utf-8"))["artifacts"]
        id2 = [i["id"] for i in idx if i["id"] != id1][0]

        # gc --keep 1 elimina id1, su carpeta vacía (si distinta) y su ref
        run_cli(self.store, "gc", "--keep", "1")
        obj1 = self.store / "objects" / id1[:2] / f"{id1}.snap"
        self.assertFalse(obj1.exists())
        if id1[:2] != id2[:2]:
            self.assertFalse(obj1.parent.exists())
        ref_dir = self.store / "refs" / "example-com-doc"
        self.assertEqual((ref_dir / "latest.id").read_text(encoding="utf-8").strip(), id2)
        self.assertEqual(len(list(ref_dir.glob("*.id"))), 2)  # 1 timestamp + latest.id

        # rm del último artefacto limpia también refs/example-com-doc
        run_cli(self.store, "rm", id2[:8])
        self.assertFalse(ref_dir.exists())

    def test_push_pull_local_and_is_remote_windows_paths(self):
        mod = load_snapart_module(self.store)
        self.assertFalse(mod.is_remote(r"C:\backup\snapstore"))
        self.assertFalse(mod.is_remote("D:/backup/snapstore"))
        self.assertFalse(mod.is_remote("C:"))
        self.assertTrue(mod.is_remote("s3:mi-bucket/snapart"))
        self.assertTrue(mod.is_remote("nas:Backup/snapstore"))

        run_cli(self.store, "create", "https://example.com/p", "--kind", "site", "--from-dir", str(self.site))
        mirror = self.tmp / "mirror"
        run_cli(self.store, "push", str(mirror))
        self.assertTrue((mirror / "refs" / "example-com-p" / "latest.id").exists())

        store2 = self.tmp / "store2"
        run_cli(store2, "pull", str(mirror))
        # Tras pull, debe poder resolver por URL gracias a refs sincronizadas
        res = run_cli(store2, "show", "https://example.com/p")
        self.assertIn("https://example.com/p", res.stdout)

    def test_selftest_does_not_pollute_user_store(self):
        self.assertFalse(self.store.exists())
        res = run_cli(self.store, "selftest")
        self.assertIn("8/8 correctos", res.stdout)
        self.assertFalse(self.store.exists())

    def test_install_sh_handles_spaces_in_skills_dir(self):
        if os.name == "nt":
            self.skipTest("install.sh es POSIX sh")
        bin_dir = self.tmp / "my bin"
        skill_dir = self.tmp / "Application Support" / "skills"
        res = subprocess.run(
            ["sh", str(REPO / "install.sh"), "--bin", str(bin_dir), "--skills-dir", str(skill_dir)],
            capture_output=True,
            text=True,
            check=True,
        )
        self.assertIn("✓ CLI", res.stdout)
        self.assertTrue((bin_dir / "snapart").is_file())
        self.assertTrue((skill_dir / "snapart" / "SKILL.md").is_file())
        self.assertTrue((skill_dir / "snapart" / "scripts" / "snapart").is_file())
        self.assertTrue((skill_dir / "snapart" / "scripts" / "snapserve").is_file())

    def test_serve_and_snapserve_delegate_to_snapview_and_fallback(self):
        if os.name == "nt":
            self.skipTest("wrapper POSIX sh")
        fake_sv = self.tmp / "snapview"
        fake_sv.write_text("#!/bin/sh\necho \"FAKE_SNAPVIEW $*\"\n", encoding="utf-8")
        fake_sv.chmod(0o755)

        env = os.environ.copy()
        env["SNAPSTORE"] = str(self.store)
        env["SNAPART_SNAPVIEW"] = str(fake_sv)

        # snapart serve delega en snapview --serve
        r_serve = subprocess.run(
            [sys.executable, str(CLI), "serve", "deadbeef", "--port", "9090", "--quiet"],
            env=env, capture_output=True, text=True, check=True,
        )
        self.assertIn("FAKE_SNAPVIEW deadbeef --port 9090 --bind 127.0.0.1 --serve --quiet", r_serve.stdout)

        # skill/scripts/snapserve ejecuta snapview --serve --port 8790 por defecto
        snapserve = REPO / "skill" / "scripts" / "snapserve"
        r_skill = subprocess.run(
            [str(snapserve), "deadbeef"],
            env=env, capture_output=True, text=True, check=True,
        )
        self.assertIn("FAKE_SNAPVIEW --serve --port 8790 deadbeef", r_skill.stdout)

        # Con --python, skill/scripts/snapserve cae al CLI Python
        run_cli(self.store, "create", "https://example.com/", "--kind", "site", "--from-dir", str(self.site))
        art_id = json.loads((self.store / "index.json").read_text(encoding="utf-8"))["artifacts"][0]["id"]
        proc = subprocess.Popen(
            [str(snapserve), art_id[:8], "--python", "--port", "0", "--quiet"],
            env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
        )
        try:
            line = proc.stdout.readline().strip()
            self.assertIn("http://127.0.0.1:", line)
            base = line.split(" en ")[-1].rstrip("/")
            self.assertIn(b"Inicio", urllib.request.urlopen(base + "/").read())
        finally:
            proc.terminate()
            proc.wait(timeout=5)
            proc.stdout.close()
            proc.stderr.close()

    def test_extract_nav_links_prioritizes_menus_and_filters_noise(self):
        mod = load_snapart_module(self.store)
        html = """<!doctype html>
        <html><body>
          <header>
            <img src="logo.png">
            <nav>
              <a href="/">Inicio</a>
              <a href="/catalogo.html">Catálogo</a>
              <a href="/popular.html">Popular</a>
              <a href="/login">Entrar</a>
              <a href="https://externo.example/x">Externo</a>
            </nav>
          </header>
          <main>
            <a href="/articulo-1.html">Art 1</a>
            <a href="/articulo-2.html?sort=asc">Con query</a>
            <a href="/foto.jpg">Imagen</a>
            <a href='\\""+USER.COVER+"\\".html'>Basura JS</a>
            <a href="/articulo-3.html">Art 3</a>
          </main>
        </body></html>"""
        urls = mod.extract_nav_links(html, "https://miweb.test/", max_pages=4)
        self.assertEqual(urls, [
            "https://miweb.test/",
            "https://miweb.test/catalogo.html",
            "https://miweb.test/popular.html",
            "https://miweb.test/articulo-1.html",
        ])
        self.assertEqual(mod._base_domain("es.novelcool.com"), "novelcool.com")
        self.assertEqual(mod._base_domain("docs.bbc.co.uk"), "bbc.co.uk")

    def test_detect_entry_respects_allowed_set(self):
        mod = load_snapart_module(self.store)
        d = self.tmp / "entry_test"
        d.mkdir()
        (d / "index.html").write_text("<h1>a</h1>", encoding="utf-8")
        (d / "real.html").write_text("<h1>b</h1>", encoding="utf-8")
        self.assertEqual(mod.detect_entry(d, "https://example.com/", allowed={"real.html"}), "real.html")

    def test_depth2_e2e_local_server_with_redirect(self):
        if not shutil.which("wget"):
            self.skipTest("requiere wget")
        from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

        pages = {
            "/portal/home.html": (
                "<!doctype html><html><body>"
                "<nav><a href='/portal/docs.html'>Docs</a><a href='/portal/about.html'>About</a></nav>"
                "<main><a href='/portal/extra.html'>Extra</a></main>"
                "</body></html>"
            ),
            "/portal/docs.html": "<!doctype html><h1>Documentacion</h1>",
            "/portal/about.html": "<!doctype html><h1>Acerca</h1>",
            "/portal/extra.html": "<!doctype html><h1>No deberia entrar con max-pages 3</h1>",
        }

        class LocalSite(BaseHTTPRequestHandler):
            def log_message(self, fmt, *args):
                pass

            def do_GET(self):
                if self.path == "/start":
                    self.send_response(302)
                    self.send_header("Location", "/portal/home.html")
                    self.end_headers()
                    return
                body = pages.get(self.path)
                if body is None:
                    self.send_error(404)
                    return
                raw = body.encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

        httpd = ThreadingHTTPServer(("127.0.0.1", 0), LocalSite)
        port = httpd.server_address[1]
        threading.Thread(target=httpd.serve_forever, daemon=True).start()
        try:
            url = f"http://127.0.0.1:{port}/start"
            # Sin --allow-private debe bloquearse por protección SSRF
            blocked = run_cli(self.store, "create", url, "--depth", "2", check=False)
            self.assertNotEqual(blocked.returncode, 0)
            self.assertIn("bloqueada", blocked.stderr.lower())

            res = run_cli(self.store, "create", url, "--depth", "2", "--max-pages", "3", "--allow-private")
            self.assertIn("✓", res.stdout)
            art_id = json.loads((self.store / "index.json").read_text(encoding="utf-8"))["artifacts"][0]["id"]
            self.assertEqual(run_cli(self.store, "verify", art_id).returncode, 0)
            obj = self.store / "objects" / art_id[:2] / f"{art_id}.snap"
            with zipfile.ZipFile(obj) as zf:
                m = json.loads(zf.read("manifest.json"))
                paths = {f["path"] for f in m["files"]}
            self.assertEqual(m["entry"], "portal/home.html")
            self.assertIn("portal/home.html", paths)
            self.assertIn("portal/docs.html", paths)
            self.assertIn("portal/about.html", paths)
            self.assertNotIn("portal/extra.html", paths)
        finally:
            httpd.shutdown()
            httpd.server_close()

    def test_catalog_serves_ui_json_artifacts_download_and_blocks_traversal(self):
        run_cli(self.store, "create", "https://example.com/a", "--kind", "site", "--from-dir", str(self.site), "--label", "ejemplo-a", "--tag", "demo")
        idx = json.loads((self.store / "index.json").read_text(encoding="utf-8"))["artifacts"]
        art_id = idx[0]["id"]

        mod = load_snapart_module(self.store)
        from http.server import ThreadingHTTPServer
        httpd = ThreadingHTTPServer(("127.0.0.1", 0), mod.make_catalog_handler(quiet=True))
        port = httpd.server_address[1]
        threading.Thread(target=httpd.serve_forever, daemon=True).start()
        base = f"http://127.0.0.1:{port}"
        try:
            with urllib.request.urlopen(base + "/") as resp_ui:
                self.assertEqual(resp_ui.headers.get("X-Content-Type-Options"), "nosniff")
                self.assertEqual(resp_ui.headers.get("Referrer-Policy"), "no-referrer")
                self.assertEqual(resp_ui.headers.get("X-Frame-Options"), "DENY")
                self.assertIn("default-src 'self'", resp_ui.headers.get("Content-Security-Policy", ""))
                ui = resp_ui.read().decode("utf-8")
            self.assertIn("snapart — catálogo", ui)
            self.assertIn("catalog-table", ui)

            cat = json.loads(urllib.request.urlopen(base + "/__snapart/catalog.json").read())
            self.assertEqual(cat["count"], 1)
            self.assertEqual(cat["artifacts"][0]["id"], art_id)
            self.assertEqual(cat["artifacts"][0]["label"], "ejemplo-a")

            # Servir contenido del artefacto en /a/<id>/ y su manifest
            page = urllib.request.urlopen(f"{base}/a/{art_id}/").read()
            self.assertIn(b"Inicio", page)
            meta = json.loads(urllib.request.urlopen(f"{base}/a/{art_id}/__snapart").read())
            self.assertEqual(meta["id"], art_id)

            # Descargar .snap
            dl = urllib.request.urlopen(f"{base}/download/{art_id}.snap").read()
            self.assertTrue(dl.startswith(b"PK\x03\x04"))

            # Fuentes autoalojadas servidas en /__snapart/fonts/
            with urllib.request.urlopen(base + "/__snapart/fonts/ark-pixel-12px-latin.woff2") as resp:
                self.assertEqual(resp.headers.get("Content-Type"), "font/woff2")
                self.assertTrue(resp.read().startswith(b"wOF2"))

            # Path traversal y /a/<inexistente> rechazados con 404
            for bad_url in (
                f"{base}/a/../../etc/passwd",
                f"{base}/a/deadbeef",
                f"{base}/__snapart/fonts/../../etc/passwd",
                f"{base}/__snapart/fonts/inexistente.woff2",
            ):
                with self.assertRaises(urllib.error.HTTPError) as ctx:
                    urllib.request.urlopen(bad_url)
                self.assertEqual(ctx.exception.code, 404)
                ctx.exception.close()
        finally:
            httpd.shutdown()
            httpd.server_close()

    def test_ssrf_and_header_validation(self):
        for bad_url in (
            "file:///etc/passwd",
            "ftp://example.com/a",
            "http://169.254.169.254/latest/meta-data/",
            "http://localhost:8080/admin",
            "http://127.0.0.1:9000/",
        ):
            r = run_cli(self.store, "probe", bad_url, check=False)
            self.assertNotEqual(r.returncode, 0, f"debió bloquear {bad_url}")

        r_crlf = run_cli(self.store, "probe", "https://example.com",
                         "--header", "X-Test: ok\r\nInjected: yes", check=False)
        self.assertNotEqual(r_crlf.returncode, 0)
        self.assertIn("inválida", r_crlf.stderr.lower())

    def test_from_dir_blocks_symlink_escape(self):
        secret = self.tmp / "secret.txt"
        secret.write_text("TOP_SECRET_TOKEN", encoding="utf-8")
        src = self.tmp / "import_dir"
        src.mkdir()
        (src / "index.html").write_text("<h1>Seguro</h1>", encoding="utf-8")
        try:
            (src / "leak.txt").symlink_to(secret)
        except OSError:
            self.skipTest("symlinks no permitidos en este entorno")

        run_cli(self.store, "create", "https://example.com/safe", "--from-dir", str(src), "--kind", "site")
        idx = json.loads((self.store / "index.json").read_text(encoding="utf-8"))["artifacts"]
        obj = self.store / "objects" / idx[0]["id"][:2] / f"{idx[0]['id']}.snap"
        with zipfile.ZipFile(obj) as zf:
            self.assertNotIn("leak.txt", zf.namelist())
            self.assertIn("index.html", zf.namelist())

    def test_probe_ssr_and_spa_detection(self):
        from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

        class ProbeSite(BaseHTTPRequestHandler):
            def log_message(self, fmt, *args):
                return

            def do_GET(self):
                pages = {
                    "/ssr": (200, "text/html; charset=utf-8",
                             "<html><head><title>Docs</title></head><body>"
                             "<nav><a href='/a'>A</a><a href='/b'>B</a><a href='/c'>C</a><a href='/d'>D</a></nav>"
                             "<main><h1>Guía</h1><p>" + ("texto real " * 30) + "</p></main></body></html>"),
                    "/spa": (200, "text/html; charset=utf-8",
                             "<html><head><title>App</title></head><body>"
                             "<div id='root'></div><script src='/1.js'></script><script src='/2.js'></script>"
                             "<script src='/3.js'></script></body></html>"),
                    "/sitemap.xml": (200, "application/xml",
                                     "<urlset><url><loc>http://127.0.0.1/ssr</loc></url></urlset>"),
                }
                code, ct, body = pages.get(self.path, (404, "text/plain", "no"))
                raw = body.encode("utf-8")
                self.send_response(code)
                self.send_header("Content-Type", ct)
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

        httpd = ThreadingHTTPServer(("127.0.0.1", 0), ProbeSite)
        port = httpd.server_address[1]
        threading.Thread(target=httpd.serve_forever, daemon=True).start()
        try:
            r_ssr = run_cli(self.store, "probe", f"http://127.0.0.1:{port}/ssr", "--allow-private", "--json")
            d_ssr = json.loads(r_ssr.stdout)
            self.assertEqual(d_ssr["status"], 200)
            self.assertFalse(d_ssr["spa_suspected"])
            self.assertEqual(d_ssr["recommended_mode"], "wget-depth2")
            self.assertGreaterEqual(d_ssr["nav_links_count"], 4)

            r_spa = run_cli(self.store, "probe", f"http://127.0.0.1:{port}/spa", "--allow-private", "--json")
            d_spa = json.loads(r_spa.stdout)
            self.assertTrue(d_spa["spa_suspected"])
            self.assertEqual(d_spa["recommended_mode"], "browser-page")
        finally:
            httpd.shutdown()
            httpd.server_close()

    def test_offline_extraction_md_text_links_audit_diff(self):
        v1 = self.tmp / "v1"
        v2 = self.tmp / "v2"
        v1.mkdir()
        v2.mkdir()
        (v1 / "index.html").write_text(
            "<html><head><title>Artículo V1</title><style>body{color:red}</style></head>"
            "<body><h1>Título</h1><p>Primer párrafo con contenido suficiente para pasar auditoría sin avisos de texto corto.</p>"
            "<a href='/interno'>Interno</a> <a href='https://externo.example/x'>Externo</a>"
            "<script>console.log('ignorar')</script></body></html>",
            encoding="utf-8",
        )
        (v2 / "index.html").write_text(
            "<html><head><title>Artículo V2</title></head>"
            "<body><h1>Título</h1><p>Segundo párrafo actualizado con contenido suficiente para auditoría limpia.</p>"
            "<a href='/interno'>Interno</a></body></html>",
            encoding="utf-8",
        )
        (v2 / "extra.txt").write_text("nuevo", encoding="utf-8")

        r1 = run_cli(self.store, "create", "https://example.com/art", "--from-dir", str(v1), "--kind", "site")
        r2 = run_cli(self.store, "create", "https://example.com/art", "--from-dir", str(v2), "--kind", "site")
        id1 = r1.stdout.splitlines()[0].split()[1]
        id2 = r2.stdout.splitlines()[0].split()[1]

        r_text = run_cli(self.store, "text", id1)
        self.assertIn("Primer párrafo", r_text.stdout)
        self.assertNotIn("console.log", r_text.stdout)
        self.assertNotIn("color:red", r_text.stdout)

        r_md = run_cli(self.store, "md", id1)
        self.assertIn("# Título", r_md.stdout)
        self.assertIn("[Interno](https://example.com/interno)", r_md.stdout)

        r_links = run_cli(self.store, "links", id1, "--internal", "--json")
        links = json.loads(r_links.stdout)
        self.assertEqual(len(links), 1)
        self.assertEqual(links[0]["href"], "https://example.com/interno")

        r_audit = run_cli(self.store, "audit", id1, "--json")
        audit = json.loads(r_audit.stdout)
        self.assertEqual(audit["title"], "Artículo V1")
        self.assertFalse(audit["spa_suspected"])

        r_diff = run_cli(self.store, "diff", id1, id2, "--text", "--json")
        diff = json.loads(r_diff.stdout)
        self.assertFalse(diff["identical"])
        self.assertEqual(diff["added"], ["extra.txt"])
        self.assertEqual(diff["modified"], ["index.html"])
        self.assertTrue(any("Primer párrafo" in ln for ln in diff["text_diff"]))

    def test_global_store_flag_config_command_and_posix_perms(self):
        custom_store = self.tmp / "custom-store"
        cfg_file = self.tmp / "cfg" / "config.json"

        # 1) --store global anula SNAPSTORE sin tocar el store por defecto
        r = run_cli(self.store, "--store", str(custom_store), "create", "https://example.com/c",
                    "--from-dir", str(self.site), "--kind", "site")
        self.assertIn("✓", r.stdout)
        self.assertTrue((custom_store / "index.json").is_file())
        self.assertFalse((self.store / "index.json").exists())

        if os.name != "nt":
            self.assertEqual(custom_store.stat().st_mode & 0o777, 0o700)
            self.assertEqual((custom_store / "index.json").stat().st_mode & 0o777, 0o600)
            snaps = list((custom_store / "objects").rglob("*.snap"))
            self.assertEqual(len(snaps), 1)
            self.assertEqual(snaps[0].stat().st_mode & 0o777, 0o600)

        # 2) snapart config --store escribe config.json de forma agnóstica al SO
        env = os.environ.copy()
        env.pop("SNAPSTORE", None)
        env["SNAPART_CONFIG"] = str(cfg_file)
        proc = subprocess.run(
            [sys.executable, str(CLI), "config", "--store", str(custom_store), "--json"],
            env=env, capture_output=True, text=True, check=True,
        )
        data = json.loads(proc.stdout)
        self.assertEqual(Path(data["store"]).resolve(), custom_store.resolve())
        self.assertTrue(cfg_file.is_file())
        self.assertEqual(json.loads(cfg_file.read_text(encoding="utf-8"))["store"], str(custom_store.resolve()))

    def test_smart_pack_compression_and_compact_flag(self):
        src = self.tmp / "media_site"
        src.mkdir()
        (src / "index.html").write_text("<h1>Compact</h1>" + ("<p>hola mundo</p>" * 80), encoding="utf-8")
        # Crear un JPEG pesado (si Pillow está disponible) para probar --compact y ZIP_STORED
        try:
            from PIL import Image
            img = Image.new("RGB", (2000, 1400), (140, 200, 255))
            img.save(src / "hero.jpg", format="JPEG", quality=98)
            has_pil = True
        except ImportError:
            (src / "hero.jpg").write_bytes(b"\xff\xd8\xff\xe0" + b"x" * 1024)
            has_pil = False

        r_norm = run_cli(self.store, "create", "https://example.com/m", "--from-dir", str(src), "--kind", "site")
        id_norm = r_norm.stdout.splitlines()[0].split()[1]
        obj_norm = next((self.store / "objects").rglob(f"{id_norm}*.snap"))
        with zipfile.ZipFile(obj_norm) as zf:
            self.assertEqual(zf.getinfo("index.html").compress_type, zipfile.ZIP_DEFLATED)
            self.assertEqual(zf.getinfo("hero.jpg").compress_type, zipfile.ZIP_STORED)

        if has_pil:
            r_cmp = run_cli(self.store, "create", "https://example.com/m", "--from-dir", str(src),
                            "--kind", "site", "--compact")
            id_cmp = r_cmp.stdout.splitlines()[0].split()[1]
            obj_cmp = next((self.store / "objects").rglob(f"{id_cmp}*.snap"))
            self.assertLess(obj_cmp.stat().st_size, obj_norm.stat().st_size)
            self.assertEqual(run_cli(self.store, "verify", id_cmp).returncode, 0)


if __name__ == "__main__":
    unittest.main()
