#!/usr/bin/env python3
"""Tests for scriptcast_gui.py against a fake core (offscreen, no accounts).

    QT_QPA_PLATFORM=offscreen python3 -m unittest linux/test_gui.py -v
"""
import json
import os
import stat
import subprocess
import sys
import tempfile
import textwrap
import time
import unittest

os.environ.setdefault("QT_QPA_PLATFORM", "offscreen")
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from PySide6.QtWidgets import QApplication, QLabel, QMessageBox, QPushButton  # noqa: E402

import scriptcast_gui as gui  # noqa: E402

FAKE_CORE = textwrap.dedent(r'''
    #!/usr/bin/env python3
    # A fake scriptcast core: records argv and stdin, answers with canned events.
    import json, os, signal, sys, time
    log = os.environ["FAKE_CORE_LOG"]
    args = sys.argv[1:]
    stdin = sys.stdin.read()
    with open(log, "a") as f:
        f.write(json.dumps({"args": args, "stdin": stdin, "env_secret": any(k.startswith("SCRIPTCAST_SECRET_") for k in os.environ)}) + "\n")
    def out(ev):
        print(json.dumps(ev), flush=True)
    cmd = args[0] if args else ""
    if cmd == "status":
        out({"type": "result", "data": {"version": "v0", "commit": "x", "config_path": "/c", "secrets_backend": "file",
             "secrets_warning": "No Secret Service found; secrets are in a 0600 file", "secrets_detail": "Turn on KWallet",
             "secrets": [{"name": "elevenlabs_api_key", "set": True}], "connected": {"elevenlabs": True, "google": bool(os.environ.get("FAKE_CORE_GOOGLE")),
             "whatsapp_cloud_api": False, "smtp": False}, "google_client": "built_in", "whatsapp_mode": "click_to_chat",
             "email_mode": "drive_invite"}})
    elif cmd == "config":
        out({"type": "result", "data": {"share_mode": "auto", "whatsapp_mode": "click_to_chat", "email_mode": "drive_invite",
             "smtp_port": 587, "message_template": "{link}", "save_local_copy": True}})
    elif cmd == "voices":
        out({"type": "result", "data": {"voices": [{"voice_id": "v1", "name": "Rachel"}, {"voice_id": "v2", "name": "Aria"}]}})
    elif cmd == "models":
        out({"type": "result", "data": {"models": [{"model_id": "eleven_v3", "name": "Eleven v3"}]}})
    elif cmd == "quota":
        out({"type": "result", "data": {"available": True, "characters_left": 5000}})
    elif cmd == "clients":
        if os.environ.get("FAKE_CORE_CLIENTS_FAIL"):
            out({"type": "error", "code": "google_reauth", "message": "Google connection expired, reconnect in Settings"})
            out({"type": "done", "ok": False})
            sys.exit(1)
        # Sorted ignoring case, the older of two same-named folders first.
        out({"type": "result", "data": {"clients": [
            {"name": "Acme Media", "id": "C1", "url": "https://drive.google.com/drive/folders/C1"},
            {"name": "acme media", "id": "C2", "url": "https://drive.google.com/drive/folders/C2"},
            {"name": "Globex", "id": "C3", "url": "https://drive.google.com/drive/folders/C3"}]}})
        out({"type": "done", "ok": True})
    elif cmd == "auth":
        if os.environ.get("FAKE_CORE_SLOW") and "--logout" not in args:
            def term(*_):
                out({"type": "error", "message": "Cancelled"})
                out({"type": "done", "ok": False})
                sys.exit(1)
            signal.signal(signal.SIGTERM, term)
            out({"type": "auth_url", "url": "https://accounts.google.com/o/oauth2/v2/auth?client_id=x"})
            time.sleep(30)
        if "--logout" in args:
            out({"type": "result", "data": {"connected": False, "was_connected": True, "revoked": True}})
        else:
            out({"type": "result", "data": {"connected": True, "email": "editor@example.com", "name": "Editor"}})
        out({"type": "done", "ok": True})
    elif cmd == "parse":
        files = [a for a in args[1:] if a not in ("--json", "--")]
        for i, p in enumerate(files):
            if p.endswith("bad.txt"):
                out({"type": "error", "job": i, "step": "parse", "message": "bad.txt: has no script text"})
                continue
            out({"type": "result", "job": i, "data": {"file": p, "title": os.path.basename(p)[:-4], "has_header": True,
                 "voice": "Rachel", "model": "", "language": "", "effective_model": "eleven_multilingual_v2",
                 "effective_voice": "Rachel", "whatsapp": ["+8801712345678"], "email": ["a@example.com"],
                 "characters": 120, "requests": 1, "mp3_path": p[:-4] + ".mp3", "warnings": []}})
        out({"type": "done", "ok": True})
    elif cmd == "run":
        mode = os.environ.get("FAKE_CORE_RUN", "")
        if mode == "killed":
            out({"type": "step", "job": 0, "step": "parse", "state": "running"})
            os.kill(os.getpid(), signal.SIGKILL)
        if mode == "early-term":  # SIGTERM kills it before it can report
            out({"type": "step", "job": 0, "step": "tts", "state": "running", "message": "Request 1 of 1", "progress": 0})
            time.sleep(30)
        if mode == "crash":
            print("panic: something broke", file=sys.stderr, flush=True)
            sys.exit(2)
        if mode == "batch":
            def result(job, title):
                out({"type": "result", "job": job, "data": {"file": "/tmp/%s.txt" % title, "title": title, "ok": True,
                     "model": "m", "characters": 1, "requests": 1, "deliveries": []}})
            result(0, "First")
            while not os.path.exists(os.environ["FAKE_CORE_GO"]):
                time.sleep(0.02)
            result(1, "Second")
            out({"type": "done", "ok": True})
            sys.exit(0)
        if os.environ.get("FAKE_CORE_SLOW"):
            def term(*_):
                out({"type": "error", "job": 0, "step": "tts", "message": "Cancelled"})
                out({"type": "done", "ok": False})
                sys.exit(1)
            signal.signal(signal.SIGTERM, term)
            out({"type": "step", "job": 0, "step": "tts", "state": "running", "message": "Request 1 of 1", "progress": 0})
            time.sleep(30)
        out({"type": "step", "job": 0, "step": "parse", "state": "running"})
        out({"type": "step", "job": 0, "step": "parse", "state": "done", "message": "120 characters · 1 request"})
        out({"type": "step", "job": 0, "step": "tts", "state": "done", "message": "Saved x.mp3"})
        out({"type": "step", "job": 0, "step": "drive", "state": "done", "message": "https://drive.google.com/drive/folders/F1"})
        out({"type": "step", "job": 0, "step": "deliver", "state": "failed"})
        out({"type": "error", "job": 0, "step": "deliver", "code": "google_reauth", "message": "Google connection expired, reconnect in Settings"})
        out({"type": "result", "job": 0, "data": {"file": "x", "title": "Ep", "client": "Acme Media", "client_folder_id": "C1",
             "ok": False, "model": "m", "characters": 1, "requests": 1,
             "folder_url": "https://drive.google.com/drive/folders/F1", "mp3_path": "/tmp/x.mp3",
             "sharing": [{"type": "anyone", "role": "reader"}],
             "deliveries": [{"channel": "email", "to": "a@example.com", "status": "failed", "detail": "Google connection expired"}]}})
        out({"type": "done", "ok": False})
        sys.exit(1)
    elif cmd == "secret":
        sys.exit(0)
    else:
        out({"type": "done", "ok": True})
''').lstrip()


def wait_until(cond, timeout=10.0):
    end = time.time() + timeout
    while time.time() < end:
        QApplication.processEvents()
        if cond():
            return True
        time.sleep(0.01)
    return False


class GUITest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.app = QApplication.instance() or QApplication([])

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        core = os.path.join(self.dir, "scriptcast")
        with open(core, "w") as f:
            f.write(FAKE_CORE)
        os.chmod(core, os.stat(core).st_mode | stat.S_IEXEC)
        self.log = os.path.join(self.dir, "calls.jsonl")
        os.environ["SCRIPTCAST_CORE"] = core
        os.environ["FAKE_CORE_LOG"] = self.log
        for k in ("FAKE_CORE_SLOW", "FAKE_CORE_GOOGLE", "FAKE_CORE_CLIENTS_FAIL", "FAKE_CORE_RUN", "FAKE_CORE_GO"):
            os.environ.pop(k, None)
        os.environ["XDG_STATE_HOME"] = os.path.join(self.dir, "state")
        self.win = gui.MainWindow()

    def tearDown(self):
        # A failed test can leave a run going; closing would then ask "Cancel
        # it and quit?" in a modal box and hang the suite.
        if self.win.run_core:
            self.win.cancel()
            wait_until(lambda: self.win.run_core is None, timeout=5)
            self.win.run_core = None
        self.win.close()
        self.win.deleteLater()

    def calls(self):
        if not os.path.exists(self.log):
            return []
        with open(self.log) as f:
            return [json.loads(line) for line in f if line.strip()]

    def script(self, name):
        p = os.path.join(self.dir, name)
        with open(p, "w") as f:
            f.write("voice: Rachel\n---\nText.\n")
        return p

    def test_find_core_prefers_override(self):
        self.assertEqual(gui.find_core(), os.environ["SCRIPTCAST_CORE"])

    def test_refresh_loads_status_voices_and_banner(self):
        self.win.refresh()
        self.assertTrue(wait_until(lambda: self.win.voice.count() >= 4 and self.win.credits == 5000))
        self.assertTrue(self.win.banner.isVisibleTo(self.win))
        self.assertIn("KWallet", self.win.banner.text())
        self.assertEqual(self.win.voice.itemText(0), "From file")
        self.assertEqual(self.win.voice.findData("v2") > 0, True)
        cmds = [c["args"][0] for c in self.calls()]
        for c in ("status", "config", "voices", "models", "quota"):
            self.assertIn(c, cmds)

    def test_settings_button_and_setup_banner(self):
        self.assertTrue(self.win.settings_btn.isVisibleTo(self.win))
        self.win.refresh()
        # The fake status has ElevenLabs but not Google connected.
        self.assertTrue(wait_until(lambda: self.win.status is not None))
        self.assertTrue(self.win.setup.isVisibleTo(self.win))
        self.assertIn("connect Google Drive", self.win.setup_text.text())
        self.assertNotIn("ElevenLabs", self.win.setup_text.text())
        self.win.settings_btn.click()
        self.assertTrue(self.win.settings is not None and self.win.settings.isVisible())
        self.assertEqual(self.win.settings.tabs.currentIndex(), 0)

    def test_add_files_parse_and_prefill(self):
        a, b = self.script("one.txt"), self.script("bad.txt")
        self.win.add_files([a, b])
        self.assertTrue(wait_until(lambda: len(self.win.previews) == 1))
        self.assertEqual(self.win.list.count(), 1)
        self.assertIn("one", self.win.list.item(0).text())
        self.assertEqual(self.win.whatsapp.text(), "+8801712345678")
        self.assertEqual(self.win.email.text(), "a@example.com")
        self.assertTrue(wait_until(lambda: self.win.errors_lay.count() == 1))
        parse = [c for c in self.calls() if c["args"][0] == "parse"][0]
        self.assertEqual(parse["args"][:3], ["parse", "--json", "--"])
        # Adding the same file again does not parse it twice.
        self.win.add_files([a])
        QApplication.processEvents()
        self.assertEqual(len(self.win.previews), 1)

    def test_run_args_pass_only_changed_recipients(self):
        a = self.script("one.txt")
        self.win.add_files([a])
        self.assertTrue(wait_until(lambda: len(self.win.previews) == 1))
        args = self.win.run_args(dry=False)
        self.assertEqual(args, ["run", "--json", "--", a])
        self.win.client.setEditText("Acme Media")
        args = self.win.run_args(dry=False)
        self.assertEqual(args, ["run", "--json", "--client=Acme Media", "--", a])
        # The name goes to the core normalised, as the core would make it.
        self.win.client.setEditText("  Acme \t  Media ")
        self.assertEqual(self.win.run_args(dry=False), ["run", "--json", "--client=Acme Media", "--", a])
        self.win.whatsapp.setText("+447700900123")
        self.win.email.setText("")
        self.win.voice.addItem("Aria", "v2")
        self.win.voice.setCurrentIndex(self.win.voice.findData("v2"))
        args = self.win.run_args(dry=True)
        self.assertEqual(args, ["run", "--json", "--dry-run", "--voice", "v2", "--whatsapp=+447700900123", "--email=", "--client=Acme Media", "--", a])

    def test_run_updates_steps_errors_and_results(self):
        a = self.script("one.txt")
        self.win.add_files([a])
        self.assertTrue(wait_until(lambda: len(self.win.previews) == 1))
        self.win.client.setEditText("Acme Media")
        self.win.run()
        self.assertTrue(self.win.cancel_btn.isVisibleTo(self.win))
        self.assertTrue(wait_until(lambda: self.win.run_core is None))
        self.assertIn("120 characters", self.win.steps["parse"].detail.text())
        self.assertEqual(self.win.results_lay.count(), 1)
        self.assertEqual(self.win.results_lay.itemAt(0).widget().title(), "Acme Media / Ep")
        self.assertEqual(self.win.errors_lay.count(), 1)
        err = self.win.errors_lay.itemAt(0).widget()
        buttons = [b.text() for b in err.findChildren(QPushButton)]
        self.assertEqual(buttons, ["Reconnect Google"])
        self.assertTrue(self.win.run_btn.isVisibleTo(self.win))

    def test_cancel_sends_sigterm(self):
        os.environ["FAKE_CORE_SLOW"] = "1"
        a = self.script("one.txt")
        self.win.add_files([a])
        self.assertTrue(wait_until(lambda: len(self.win.previews) == 1))
        self.win.client.setEditText("Acme Media")
        self.win.run()
        self.assertTrue(wait_until(lambda: "Request 1 of 1" in self.win.steps["tts"].detail.text()))
        start = time.time()
        self.win.cancel()
        self.assertTrue(wait_until(lambda: self.win.run_core is None, timeout=5))
        self.assertLess(time.time() - start, 2.5)
        self.assertEqual(self.win.errors_lay.count(), 1)

    def ready(self, *names):
        """The window with scripts (default one.txt) and a client."""
        names = names or ("one.txt",)
        for n in names:
            self.win.add_files([self.script(n)])
        self.assertTrue(wait_until(lambda: len(self.win.previews) == len(names)))
        self.win.client.setEditText("Acme Media")

    def error_texts(self):
        texts = []
        for i in range(self.win.errors_lay.count()):
            # The message is the label that wraps (the other is the icon).
            texts += [lab.text() for lab in self.win.errors_lay.itemAt(i).widget().findChildren(QLabel) if lab.wordWrap()]
        return texts

    # bugs.txt item 3: a core that fails outside its own error handling used
    # to leave blank steps and nothing but a line in the collapsed log.
    def test_a_killed_core_is_reported(self):
        os.environ["FAKE_CORE_RUN"] = "killed"
        self.ready()
        self.win.run()
        self.assertTrue(wait_until(lambda: self.win.run_core is None))
        self.assertTrue(any("stopped unexpectedly" in t for t in self.error_texts()), self.error_texts())
        self.assertEqual(self.win.steps["parse"].state, "failed")
        self.assertTrue(self.win.run_btn.isVisibleTo(self.win))

    def test_a_crash_is_reported_with_its_trace_in_the_log(self):
        os.environ["FAKE_CORE_RUN"] = "crash"
        self.ready()
        self.win.run()
        self.assertTrue(wait_until(lambda: self.win.run_core is None))
        texts = self.error_texts()
        self.assertTrue(any("stopped before it finished (exit code 2)" in t and "panic: something broke" in t for t in texts), texts)
        self.assertIn("core: panic: something broke", self.win.log.toPlainText())

    def test_a_missing_core_is_reported(self):
        self.ready()
        find_core = gui.find_core
        gui.find_core = lambda: None
        try:
            self.win.run()
            self.assertTrue(wait_until(lambda: self.win.run_core is None))
            self.assertTrue(any("core was not found" in t for t in self.error_texts()), self.error_texts())
            n = self.win.errors_lay.count()
            self.win.add_files([self.script("two.txt")])  # Open…
            self.assertTrue(wait_until(lambda: self.win.errors_lay.count() == n + 1))
            self.assertEqual(len(self.win.previews), 1)
            self.win.refresh()
            self.assertTrue(wait_until(lambda: "core was not found" in self.win.banner.text()))
            self.assertTrue(self.win.banner.isVisibleTo(self.win))
        finally:
            gui.find_core = find_core

    def test_cancel_before_the_core_can_report_says_cancelled(self):
        os.environ["FAKE_CORE_RUN"] = "early-term"
        self.ready()
        self.win.run()
        self.assertTrue(wait_until(lambda: "Request 1 of 1" in self.win.steps["tts"].detail.text()))
        self.win.cancel()
        self.assertTrue(wait_until(lambda: self.win.run_core is None, timeout=5))
        self.assertEqual(self.error_texts(), ["Cancelled."])
        self.assertEqual(self.win.steps["tts"].state, "failed")

    # Each result shows as its script finishes (as in the macOS app).
    def test_batch_results_show_as_each_script_finishes(self):
        go = os.path.join(self.dir, "go")
        os.environ["FAKE_CORE_RUN"] = "batch"
        os.environ["FAKE_CORE_GO"] = go
        self.ready()
        self.win.run()
        self.assertTrue(wait_until(lambda: self.win.results_lay.count() == 1))
        self.assertIsNotNone(self.win.run_core)
        open(go, "w").close()
        self.assertTrue(wait_until(lambda: self.win.run_core is None))
        titles = [self.win.results_lay.itemAt(i).widget().title() for i in range(self.win.results_lay.count())]
        self.assertEqual(titles, ["First", "Second"])
        self.assertEqual(self.error_texts(), [])

    # Smaller issue: Open… (button and File menu) and drops add nothing
    # during a run, since the list is the run's job list.
    def test_open_and_drops_are_off_during_a_run(self):
        os.environ["FAKE_CORE_SLOW"] = "1"
        self.ready()
        self.assertTrue(self.win.open_action.isEnabled())
        self.win.run()
        self.assertTrue(wait_until(lambda: "Request 1 of 1" in self.win.steps["tts"].detail.text()))
        for w in (self.win.open_action, self.win.open_btn, self.win.list):
            self.assertFalse(w.isEnabled(), w)
        parses = len([c for c in self.calls() if c["args"][:1] == ["parse"]])
        self.win.add_files([self.script("two.txt")])
        self.win.list.dropped.emit([self.script("three.txt")])
        self.win.clear_scripts()
        wait_until(lambda: False, timeout=0.3)
        self.assertEqual(len([c for c in self.calls() if c["args"][:1] == ["parse"]]), parses)
        self.assertEqual(len(self.win.previews), 1)
        self.win.cancel()
        self.assertTrue(wait_until(lambda: self.win.run_core is None, timeout=5))
        self.assertTrue(self.win.open_action.isEnabled())

    # bugs.txt item 4: however the app quits, a running core is stopped, so
    # it does not finish a paid voiceover nobody will see.
    def test_quitting_stops_a_run(self):
        os.environ["FAKE_CORE_SLOW"] = "1"
        self.ready()
        self.win.run()
        self.assertTrue(wait_until(lambda: "Request 1 of 1" in self.win.steps["tts"].detail.text()))
        start = time.time()
        self.app.aboutToQuit.emit()
        self.assertTrue(wait_until(lambda: self.win.run_core is None, timeout=5))
        self.assertLess(time.time() - start, 4)
        self.assertIn("Cancelled", self.error_texts())

    def test_closing_the_window_stops_a_run_and_a_settings_action(self):
        os.environ["FAKE_CORE_SLOW"] = "1"
        self.ready()
        self.win.run()
        self.assertTrue(wait_until(lambda: "Request 1 of 1" in self.win.steps["tts"].detail.text()))
        self.win.open_settings(0)
        s = self.win.settings
        s.connect_google()
        self.assertTrue(wait_until(lambda: "accounts.google.com" in s.auth_link.text()))
        question = gui.QMessageBox.question
        gui.QMessageBox.question = lambda *a, **k: QMessageBox.Yes
        try:
            start = time.time()
            self.win.close()
            self.assertLess(time.time() - start, 4)
        finally:
            gui.QMessageBox.question = question
        self.assertIsNone(self.win.run_core)
        self.assertTrue(wait_until(lambda: s.busy_core is None, timeout=5))
        self.assertEqual(s.notice.text(), "Cancelled")

    def test_secrets_go_on_stdin_only(self):
        self.win.open_settings(0)
        s = self.win.settings
        row = s.secret_rows["elevenlabs_api_key"]
        secret = "sk_fake_gui_test_value_0001"
        row.edit.setText(secret)
        s.save_secret("elevenlabs_api_key", row.edit)
        self.assertEqual(row.edit.text(), "")
        self.assertTrue(wait_until(lambda: any(c["args"][:2] == ["secret", "set"] for c in self.calls())))
        call = [c for c in self.calls() if c["args"][:2] == ["secret", "set"]][0]
        self.assertEqual(call["args"], ["secret", "set", "elevenlabs_api_key"])
        self.assertEqual(call["stdin"], secret)
        for c in self.calls():
            self.assertNotIn(secret, " ".join(c["args"]))
            self.assertFalse(c["env_secret"])

    def test_settings_save_config(self):
        self.win.open_settings(3)
        s = self.win.settings
        s.country.setText("880")
        s.save_config({"default_country_code": "880", "share_mode": "private"})
        self.assertTrue(wait_until(lambda: any(c["args"][:2] == ["config", "set"] for c in self.calls())))
        call = [c for c in self.calls() if c["args"][:2] == ["config", "set"]][0]
        self.assertEqual(call["args"], ["config", "set", "default_country_code=880", "share_mode=private"])

    # Client field (Phase 12) -------------------------------------------------

    def test_clients_fill_the_combo_box(self):
        self.win.client.setEditText("Initech")
        self.win.refresh_clients()
        self.assertTrue(wait_until(lambda: not self.win.clients_busy))
        self.assertTrue(self.win.clients_loaded)
        items = [self.win.client.itemText(i) for i in range(self.win.client.count())]
        # Two folders that differ only in case are one client: the older is kept.
        self.assertEqual(items, ["Acme Media", "Globex"])
        self.assertEqual(self.win.client.itemData(0), "C1")
        # Filling the list keeps what was typed and picks nothing for the user.
        self.assertEqual(self.win.client.currentText(), "Initech")
        self.win.client.setCurrentIndex(1)
        self.assertEqual(self.win.client.currentText(), "Globex")
        self.assertEqual(self.win.client_hint.text(), "Existing client folder.")
        call = [c for c in self.calls() if c["args"][0] == "clients"][0]
        self.assertEqual(call["args"], ["clients", "--json"])

    def test_client_caption(self):
        hint = self.win.client_hint
        self.assertEqual(hint.text(), "The link goes to Drive folder <client> / <title>.")
        self.assertTrue(hint.isVisibleTo(self.win))
        # The list is not loaded: nothing about whether the folder exists.
        self.win.client.setEditText("Acme Media")
        self.assertEqual(hint.text(), "")
        self.assertFalse(hint.isVisibleTo(self.win))
        self.win.refresh_clients()
        self.assertTrue(wait_until(lambda: not self.win.clients_busy))
        self.assertEqual(hint.text(), "Existing client folder.")
        self.win.client.setEditText("  acme   MEDIA ")
        self.assertEqual(hint.text(), 'Uses the existing folder "Acme Media".')
        self.win.client.setEditText("Initech")
        self.assertEqual(hint.text(), "New client: this folder is created on the first run.")
        self.win.client.setEditText("a" * 101)
        self.assertEqual(hint.text(), "The client name is 101 characters long; the limit is 100")
        self.win.client.setEditText(" \t ")
        self.assertEqual(hint.text(), "The link goes to Drive folder <client> / <title>.")
        # The listing fails: no word on existence, a log line, no error box.
        os.environ["FAKE_CORE_CLIENTS_FAIL"] = "1"
        self.win.client.setEditText("Initech")
        self.win.refresh_clients()
        self.assertTrue(wait_until(lambda: not self.win.clients_busy))
        self.assertFalse(self.win.clients_loaded)
        self.assertEqual(self.win.client.count(), 0)
        self.assertEqual(self.win.client.currentText(), "Initech")
        self.assertEqual(hint.text(), "")
        self.assertIn("Could not load the client folders: Google connection expired", self.win.log.toPlainText())
        self.assertEqual(self.win.errors_lay.count(), 0)

    def test_run_and_check_need_a_client(self):
        a = self.script("one.txt")
        self.win.add_files([a])
        self.assertTrue(wait_until(lambda: len(self.win.previews) == 1))
        for text in ("", "   ", " \t  "):
            self.win.client.setEditText(text)
            self.assertFalse(self.win.run_btn.isEnabled(), repr(text))
            self.assertFalse(self.win.check_btn.isEnabled(), repr(text))
            self.assertEqual(self.win.run_btn.toolTip(), "Type the client name")
            self.assertEqual(self.win.check_btn.toolTip(), "Type the client name")
        # A name the core would refuse cannot run either.
        self.win.client.setEditText("a" * 101)
        self.assertFalse(self.win.run_btn.isEnabled())
        self.win.run()
        self.win.run(dry=True)
        self.assertIsNone(self.win.run_core)
        self.assertFalse(any(c["args"][0] == "run" for c in self.calls()))
        self.win.client.setEditText(" Acme Media ")
        self.assertTrue(self.win.run_btn.isEnabled())
        self.assertTrue(self.win.check_btn.isEnabled())
        self.assertNotEqual(self.win.run_btn.toolTip(), "Type the client name")
        # No scripts: still disabled, whatever the client.
        self.win.clear_scripts()
        self.assertFalse(self.win.run_btn.isEnabled())
        self.win.add_files([a])
        self.assertTrue(wait_until(lambda: len(self.win.previews) == 1))
        # The field is disabled while running.
        os.environ["FAKE_CORE_SLOW"] = "1"
        self.win.run()
        self.assertFalse(self.win.client.isEnabled())
        self.assertTrue(wait_until(lambda: "Request 1 of 1" in self.win.steps["tts"].detail.text()))
        self.win.cancel()
        self.assertTrue(wait_until(lambda: self.win.run_core is None, timeout=5))
        self.assertTrue(self.win.client.isEnabled())
        run = [c for c in self.calls() if c["args"][0] == "run"][0]
        self.assertEqual(run["args"][-3:], ["--client=Acme Media", "--", a])

    def test_clients_refresh_points(self):
        def listings():
            return sum(1 for c in self.calls() if c["args"][0] == "clients")

        # Launch without Google: no listing.
        self.win.refresh(with_clients=True)
        self.assertTrue(wait_until(lambda: self.win.status is not None))
        self.assertEqual(self.win.clients_requests, 0)
        # Launch with Google: one listing.
        os.environ["FAKE_CORE_GOOGLE"] = "1"
        self.win.status = None
        self.win.refresh(with_clients=True)
        self.assertTrue(wait_until(lambda: self.win.clients_loaded and not self.win.clients_busy))
        self.assertEqual(self.win.clients_requests, 1)
        # A plain refresh (after saving a setting) does not list again.
        self.win.status = None
        self.win.refresh()
        self.assertTrue(wait_until(lambda: self.win.status is not None))
        self.assertEqual(self.win.clients_requests, 1)
        # A dry run does not list; a real run does.
        a = self.script("one.txt")
        self.win.add_files([a])
        self.assertTrue(wait_until(lambda: len(self.win.previews) == 1))
        self.win.client.setEditText("Acme Media")
        self.win.run(dry=True)
        self.assertTrue(wait_until(lambda: self.win.run_core is None))
        self.assertEqual(self.win.clients_requests, 1)
        self.win.run()
        self.assertTrue(wait_until(lambda: self.win.run_core is None))
        self.assertEqual(self.win.clients_requests, 2)
        self.assertTrue(wait_until(lambda: not self.win.clients_busy and listings() == 2))
        # Connecting Google lists; disconnecting empties the list.
        self.win.open_settings(0)
        self.win.settings.connect_google()
        self.assertTrue(wait_until(lambda: self.win.clients_requests == 3 and not self.win.clients_busy))
        self.assertTrue(self.win.clients_loaded)
        self.assertTrue(wait_until(lambda: self.win.settings.busy_core is None))
        self.win.settings.disconnect_google()
        self.assertTrue(wait_until(lambda: self.win.settings.busy_core is None))
        self.assertFalse(self.win.clients_loaded)
        self.assertEqual(self.win.client.count(), 0)
        self.assertEqual(self.win.client.currentText(), "Acme Media")

    def test_client_is_not_saved_across_launches(self):
        self.win.client.setEditText("Acme Media")
        self.win.close()
        again = gui.MainWindow()
        try:
            self.assertEqual(again.client.currentText(), "")
        finally:
            again.close()
            again.deleteLater()
        state = gui.gui_state_path()
        if os.path.exists(state):
            with open(state, encoding="utf-8") as f:
                self.assertNotIn("Acme", f.read())

    def test_screenshots(self):
        out = os.path.join(self.dir, "shots")
        gui.screenshots(out)
        names = sorted(os.listdir(out))
        self.assertEqual(names, ["main-empty.png", "main-result.png", "settings-accounts.png",
                                 "settings-email.png", "settings-general.png", "settings-whatsapp.png"])
        for n in names:
            self.assertGreater(os.path.getsize(os.path.join(out, n)), 5000)


HUNDRED = "\u0995" * 99 + "x"  # 100 code points, 298 bytes in UTF-8

# (input, normalised name or "", part of the refusal or ""), as
# TestNormalizeClientName in internal/google/clients_test.go. An empty name is
# ("", "", ""): the field explains itself instead of showing an error.
CLIENT_NAME_CASES = [
    ("Acme Media", "Acme Media", ""),
    ("   Acme    Media  ", "Acme Media", ""),
    ("\tAcme\t\tMedia\t", "Acme Media", ""),
    ("Acme \t Media", "Acme Media", ""),
    ("Acme\u00a0\u3000Media", "Acme Media", ""),
    ("Acme\u1680\u2000\u200a\u202f\u205fMedia", "Acme Media", ""),
    ("aCME mEDIA", "aCME mEDIA", ""),
    (" \u098f\u0995\u09ae\u09bf  \u09ae\u09bf\u09a1\u09bf\u09af\u09bc\u09be ", "\u098f\u0995\u09ae\u09bf \u09ae\u09bf\u09a1\u09bf\u09af\u09bc\u09be", ""),
    ("Acme / Media's \"Shorts\"", "Acme / Media's \"Shorts\"", ""),
    ("Acme\u200bMedia", "Acme\u200bMedia", ""),  # a format character is not white space
    ("", "", ""),
    ("   ", "", ""),
    ("\t\t", "", ""),
    ("Acme\nMedia", "", "control character (U+000A)"),
    ("Acme Media\r", "", "control character (U+000D)"),
    ("Acme\x00Media", "", "control character (U+0000)"),
    ("Acme\x07", "", "control character"),
    ("\x1b[31mAcme", "", "control character"),
    ("Acme\x7f", "", "control character (U+007F)"),
    ("Acme\u0085Media", "", "control character (U+0085)"),
    ("Acme Media\u0085", "", "control character (U+0085)"),
    ("\n", "", "control character"),
    ("Acme\u2028Media", "", "control character (U+2028)"),
    ("Acme\u2029Media", "", "control character (U+2029)"),
    ("Acme\u009bMedia", "", "control character (U+009B)"),
    ("Acme\udcffMedia", "", "UTF-8"),
    (HUNDRED, HUNDRED, ""),
    ("  " + "a" * 50 + "    " + "b" * 49 + "  ", "a" * 50 + " " + "b" * 49, ""),
    (HUNDRED + "y", "", "101 characters long; the limit is 100"),
    ("a" * 101, "", "101 characters long; the limit is 100"),
]

# Names the real-core test runs through both the GUI's rules and the core.
CLIENT_NAMES_FOR_THE_CORE = [
    "Acme Media", "  acme \t  Media ", "Acme\u00a0\u3000Media", " \u098f\u0995\u09ae\u09bf  \u09ae\u09bf ",
    "Acme\u200bMedia", "\t", "Acme\nMedia", "Acme\u0085Media", "Acme\u2028Media", "Acme\u009bMedia",
    HUNDRED, HUNDRED + "y", "  " + "a" * 50 + "    " + "b" * 49 + "  ",
]


class ClientNameTest(unittest.TestCase):
    """The Client field's rules, which must match the core's
    (google.NormalizeClientName and SameClient)."""

    def test_check_client_name(self):
        for text, want, bad in CLIENT_NAME_CASES:
            name, problem = gui.check_client_name(text)
            self.assertEqual(name, want, repr(text))
            if bad:
                self.assertIn(bad, problem, repr(text))
            else:
                self.assertEqual(problem, "", repr(text))

    def test_messages_match_the_core(self):
        self.assertEqual(gui.check_client_name("Acme\u0085")[1],
                         "The client name contains a line break or another control character (U+0085); type the name on one line")
        self.assertEqual(gui.check_client_name("a" * 101)[1], "The client name is 101 characters long; the limit is 100")
        self.assertEqual(gui.check_client_name("Acme\udcff")[1], "The client name is not valid UTF-8 text; type it again")

    def test_same_client(self):
        for a, b, want in [
            ("Acme Media", "Acme Media", True),
            ("Acme Media", "acme media", True),
            ("Acme Media", "  ACME   media ", True),
            ("Acme Media", "Acme\tMedia", True),
            ("Acme Media", "AcmeMedia", False),
            ("Acme Media", "Acme Medias", False),
            ("Stra\u00dfe", "STRASSE", False),  # simple case folding only, as Go's strings.EqualFold
            ("Stra\u00dfe", "STRA\u1e9eE", True),
            ("\u03a9mega", "\u03c9MEGA", True),
            ("\u03c3\u03c2", "\u03a3\u03a3", True),
            ("\u212a", "k", True),  # Kelvin sign
            ("\u017f", "S", True),  # long s
            ("\u0131", "i", False),  # dotless i is not in Go's orbit of i
            ("\u0130", "i", False),
            ("\u00e9", "e\u0301", False),  # no Unicode normalisation (NFC), as the core
        ]:
            self.assertEqual(gui.same_client(a, b), want, (a, b))

    def test_caption(self):
        clients = [{"name": "Acme Media"}, {"name": "acme media"}, {"name": "Globex"}]
        layout = "The link goes to Drive folder <client> / <title>."
        for text, listed, want in [
            ("", clients, layout),
            ("  ", None, layout),
            ("Acme Media", None, ""),
            ("Acme Media", clients, "Existing client folder."),
            ("Acme  Media ", clients, "Existing client folder."),
            ("ACME MEDIA", clients, 'Uses the existing folder "Acme Media".'),
            ("globex", clients, 'Uses the existing folder "Globex".'),
            ("Initech", clients, "New client: this folder is created on the first run."),
            ("Initech", [], "New client: this folder is created on the first run."),
            ("Acme\nMedia", clients, "The client name contains a line break or another control character (U+000A); type the name on one line"),
        ]:
            self.assertEqual(gui.client_caption(text, listed), want, (text, listed))

    def test_suggestions_merge_same_named_folders(self):
        clients = [{"name": "Acme Media", "id": "C1"}, {"name": "ACME  media", "id": "C2"}, {"name": "Globex", "id": "C3"}]
        self.assertEqual([c["id"] for c in gui.client_suggestions(clients)], ["C1", "C3"])


class CoreResultTest(unittest.TestCase):
    def test_unreported_failure(self):
        R = gui.CoreResult
        reported = [{"type": "error", "message": "x"}, {"type": "done", "ok": False}]
        self.assertIsNone(R(1, reported, "").unreported_failure())
        self.assertIsNone(R(0, [{"type": "done", "ok": True}], "").unreported_failure())
        self.assertEqual(R(127, [], "The scriptcast core was not found").unreported_failure(), "The scriptcast core was not found")
        self.assertEqual(R(126, [], "Cannot start the Scriptcast core: x").unreported_failure(), "Cannot start the Scriptcast core: x")
        self.assertIn("crashed or was killed", R(1, reported, "", crashed=True).unreported_failure())
        self.assertEqual(R(1, [], "", crashed=True, cancelled=True).unreported_failure(), "Cancelled.")
        self.assertEqual(R(1, [{"type": "step"}], "", cancelled=True).unreported_failure(), "Cancelled.")
        msg = R(2, [{"type": "step"}], "panic: x\n" + "goroutine 1\n" * 200).unreported_failure()
        self.assertTrue(msg.startswith("The Scriptcast core stopped before it finished (exit code 2). panic: x"), msg)
        self.assertLess(len(msg), 800)
        self.assertEqual(R(0, [], "").unreported_failure(), "The Scriptcast core stopped before it finished (exit code 0).")
        self.assertFalse(R(0, [], "", crashed=True).ok)

    def test_connected_message(self):
        def r(data):
            return gui.CoreResult(0, [{"type": "result", "data": data}, {"type": "done", "ok": True}], "")
        self.assertEqual(gui.connected_message(r({"email": "editor@example.com", "name": "Editor"})), "Connected as editor@example.com.")
        self.assertEqual(gui.connected_message(r({"email": "", "name": "Editor Name"})), "Connected as Editor Name.")
        self.assertEqual(gui.connected_message(r({"email": " ", "name": ""})), "Connected.")
        self.assertEqual(gui.connected_message(r({})), "Connected.")


class RealCoreTest(unittest.TestCase):
    """The GUI against the real Go core, for the commands that need no
    account or network. Set SCRIPTCAST_REAL_CORE to a built core."""

    @classmethod
    def setUpClass(cls):
        cls.app = QApplication.instance() or QApplication([])

    def setUp(self):
        core = os.environ.get("SCRIPTCAST_REAL_CORE")
        if not core:
            self.skipTest("set SCRIPTCAST_REAL_CORE to a built scriptcast core")
        self.dir = tempfile.mkdtemp()
        os.environ["SCRIPTCAST_CORE"] = os.path.abspath(core)
        os.environ["XDG_CONFIG_HOME"] = os.path.join(self.dir, "config")
        os.environ["XDG_STATE_HOME"] = os.path.join(self.dir, "state")
        # No Secret Service: the core falls back to a file in the temp dir.
        os.environ["DBUS_SESSION_BUS_ADDRESS"] = "disabled:"
        self.win = gui.MainWindow()

    def tearDown(self):
        self.win.close()

    def test_status_config_parse_and_dry_run(self):
        self.win.refresh()
        self.assertTrue(wait_until(lambda: self.win.status is not None and self.win.config is not None))
        self.assertIn(self.win.status["secrets_backend"], ("file", "secret-service"))
        self.assertEqual(self.win.config["share_mode"], "auto")
        sample = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "examples", "Sample Episode.txt")
        self.win.add_files([sample])
        self.assertTrue(wait_until(lambda: len(self.win.previews) == 1))
        p = self.win.previews[0]
        self.assertEqual(p["title"], "Agentic AI Ep 3 - Tool Calling")
        self.assertEqual(p["effective_voice"], "Rachel")
        self.assertEqual(p["whatsapp"], ["+12025550143"])
        self.assertGreater(p["characters"], 100)
        self.assertIn("characters", self.win.estimate.text())
        self.win.client.setEditText("Self Test")
        self.assertTrue(self.win.check_btn.isEnabled())
        self.win.run(dry=True)
        self.assertTrue(wait_until(lambda: self.win.run_core is None, timeout=30))
        self.assertEqual(self.win.results_lay.count(), 1)
        self.assertEqual(self.win.results_lay.itemAt(0).widget().title(), "Self Test / Agentic AI Ep 3 - Tool Calling")
        self.assertIn("dry run", self.win.steps["tts"].detail.text())
        self.win.open_settings(3)
        self.assertTrue(wait_until(lambda: self.win.settings.message.toPlainText() != ""))

    def test_client_rules_match_the_core(self):
        sample = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "examples", "Sample Episode.txt")
        for name in CLIENT_NAMES_FOR_THE_CORE:
            p = subprocess.run([os.environ["SCRIPTCAST_CORE"], "run", "--json", "--dry-run", "--client=" + name, "--", sample],
                               capture_output=True, timeout=30)
            evs = [json.loads(line) for line in p.stdout.decode("utf-8").splitlines() if line.strip()]
            refused = p.returncode == 2 and any(e.get("type") == "error" and e.get("code") == "client_invalid" for e in evs)
            results = [e["data"] for e in evs if e.get("type") == "result"]
            core = None if refused else (results[0]["client"] if results else "exit %d" % p.returncode)
            self.assertEqual(gui.check_client_name(name)[0] or None, core, repr(name))

    def test_a_title_with_next_line_arrives_whole(self):
        # bugs.txt item 2: U+0085 (NEXT LINE) in a title and a file name. The
        # core now escapes it, so even str.splitlines keeps one event a line.
        p = os.path.join(self.dir, "Ep\u00855.txt")
        with open(p, "w", encoding="utf-8") as f:
            f.write("title: Ep\u00855 Hindi\nvoice: Rachel\n---\nText.\n")
        out = subprocess.run([os.environ["SCRIPTCAST_CORE"], "parse", "--json", "--", p], capture_output=True, timeout=30).stdout.decode("utf-8")
        self.assertNotIn("\u0085", out)
        self.assertEqual([json.loads(line)["type"] for line in out.splitlines() if line.strip()], ["result", "done"])
        self.win.add_files([p])
        self.assertTrue(wait_until(lambda: len(self.win.previews) == 1, timeout=30))
        self.assertEqual(self.win.previews[0]["title"], "Ep\u00855 Hindi")
        self.win.client.setEditText("Self Test")
        self.win.run(dry=True)
        self.assertTrue(wait_until(lambda: self.win.run_core is None, timeout=30))
        self.assertEqual(self.win.results_lay.count(), 1)
        self.assertEqual(self.win.errors_lay.count(), 0)

    def test_clients_without_google(self):
        self.win.refresh_clients()
        self.assertTrue(wait_until(lambda: not self.win.clients_busy, timeout=30))
        self.assertFalse(self.win.clients_loaded)
        self.assertIn("Could not load the client folders", self.win.log.toPlainText())
        self.assertEqual(self.win.errors_lay.count(), 0)


if __name__ == "__main__":
    unittest.main()
