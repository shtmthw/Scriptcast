#!/usr/bin/env python3
"""Tests for scriptcast_gui.py against a fake core (offscreen, no accounts).

    QT_QPA_PLATFORM=offscreen python3 -m unittest linux/test_gui.py -v
"""
import json
import os
import stat
import sys
import tempfile
import textwrap
import time
import unittest

os.environ.setdefault("QT_QPA_PLATFORM", "offscreen")
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from PySide6.QtWidgets import QApplication, QPushButton  # noqa: E402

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
             "secrets": [{"name": "elevenlabs_api_key", "set": True}], "connected": {"elevenlabs": True, "google": False,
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
        out({"type": "result", "job": 0, "data": {"file": "x", "title": "Ep", "ok": False, "model": "m", "characters": 1, "requests": 1,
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
        os.environ.pop("FAKE_CORE_SLOW", None)
        os.environ["XDG_STATE_HOME"] = os.path.join(self.dir, "state")
        self.win = gui.MainWindow()

    def tearDown(self):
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
        self.win.client = "Acme Media"
        args = self.win.run_args(dry=False)
        self.assertEqual(args, ["run", "--json", "--client=Acme Media", "--", a])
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
        self.win.run()
        self.assertTrue(self.win.cancel_btn.isVisibleTo(self.win))
        self.assertTrue(wait_until(lambda: self.win.run_core is None))
        self.assertIn("120 characters", self.win.steps["parse"].detail.text())
        self.assertEqual(self.win.results_lay.count(), 1)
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
        self.win.run()
        self.assertTrue(wait_until(lambda: "Request 1 of 1" in self.win.steps["tts"].detail.text()))
        start = time.time()
        self.win.cancel()
        self.assertTrue(wait_until(lambda: self.win.run_core is None, timeout=5))
        self.assertLess(time.time() - start, 2.5)
        self.assertEqual(self.win.errors_lay.count(), 1)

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

    def test_screenshots(self):
        out = os.path.join(self.dir, "shots")
        gui.screenshots(out)
        names = sorted(os.listdir(out))
        self.assertEqual(names, ["main-empty.png", "main-result.png", "settings-accounts.png",
                                 "settings-email.png", "settings-general.png", "settings-whatsapp.png"])
        for n in names:
            self.assertGreater(os.path.getsize(os.path.join(out, n)), 5000)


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
        self.win.client = "Self Test"
        self.win.run(dry=True)
        self.assertTrue(wait_until(lambda: self.win.run_core is None, timeout=30))
        self.assertEqual(self.win.results_lay.count(), 1)
        self.assertIn("dry run", self.win.steps["tts"].detail.text())
        self.win.open_settings(3)
        self.assertTrue(wait_until(lambda: self.win.settings.message.toPlainText() != ""))


if __name__ == "__main__":
    unittest.main()
