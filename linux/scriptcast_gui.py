#!/usr/bin/env python3
"""Scriptcast for Linux: a thin Qt (PySide6) window over the scriptcast core.

The core does all the work and is the only part that touches the network or
the keychain. This GUI runs it with QProcess, reads one JSON event per line
and passes secrets on stdin only. Qt follows the Breeze theme on KDE Plasma.

    scriptcast-gui [FILE.txt ...]
    scriptcast-gui --screenshots DIR   (offscreen screenshots, for CI)
"""

import json
import os
import shutil
import sys
import unicodedata

from PySide6.QtCore import QObject, QProcess, QSize, Qt, QTimer, QUrl, Signal
from PySide6.QtGui import QAction, QDesktopServices, QGuiApplication, QIcon, QKeySequence
from PySide6.QtWidgets import (
    QApplication, QCheckBox, QComboBox, QCompleter, QDialog, QDialogButtonBox, QFileDialog,
    QFormLayout, QFrame, QGridLayout, QGroupBox, QHBoxLayout, QLabel, QLineEdit,
    QListWidget, QListWidgetItem, QMainWindow, QMessageBox, QPlainTextEdit,
    QProgressBar, QPushButton, QScrollArea, QSizePolicy, QSpinBox, QTabWidget,
    QToolButton, QVBoxLayout, QWidget,
)

APP_NAME = "Scriptcast"
HERE = os.path.dirname(os.path.abspath(__file__))

STEPS = [("parse", "Read script"), ("tts", "Voiceover"), ("drive", "Google Drive"), ("deliver", "Send link")]

# Error codes the GUI maps to a fix (docs/PLAN.md).
FIXES = {
    "google_reauth": ("Reconnect Google", "reconnect"),
    "google_not_connected": ("Connect Google", "reconnect"),
    "eleven_auth": ("Open Accounts settings", 0),
    "eleven_quota": ("Open Accounts settings", 0),
    "whatsapp_auth": ("Open WhatsApp settings", 1),
    "whatsapp_template": ("Open WhatsApp settings", 1),
    "smtp_auth": ("Open Email settings", 2),
    "phone_invalid": ("Open General settings", 3),
}


# Client names ---------------------------------------------------------------
#
# The Client field follows the core's rules exactly (google.NormalizeClientName
# and SameClient in internal/google/clients.go); keep the two in step. The
# Swift copy is ClientName in macos/Sources/AppState.swift.

CLIENT_NAME_MAX = 100
# Go's unicode.IsSpace: tab to CR, space, U+0085, U+00A0 and the rest of
# Unicode White_Space.
CLIENT_SPACES = "\t\n\v\f\r \x85\xa0\u1680" + "".join(chr(c) for c in range(0x2000, 0x200B)) + "\u2028\u2029\u202f\u205f\u3000"
_TO_SPACE = {ord(c): " " for c in CLIENT_SPACES}
CLIENT_LAYOUT_HINT = "The link goes to Drive folder <client> / <title>."


def _collapse_spaces(text):
    return " ".join(w for w in text.translate(_TO_SPACE).split(" ") if w)


def check_client_name(text):
    """(name, problem) for the Client field. A name the core accepts gives the
    normalised name (white space runs collapsed to one space, trimmed) and "".
    A refused one gives "" and the core's reason. An empty one gives ("", "")."""
    try:
        text.encode("utf-8")
    except UnicodeEncodeError:
        return "", "The client name is not valid UTF-8 text; type it again"
    for c in text:
        if c != "\t" and (unicodedata.category(c) == "Cc" or c in "\u2028\u2029"):
            return "", ("The client name contains a line break or another control character (U+%04X); "
                        "type the name on one line" % ord(c))
    name = _collapse_spaces(text)
    if len(name) > CLIENT_NAME_MAX:
        return "", "The client name is %d characters long; the limit is %d" % (len(name), CLIENT_NAME_MAX)
    return name, ""


def _fold(c):
    """One character in Go's simple case folding (strings.EqualFold): no
    one-to-many mappings, so ß stays apart from SS, and dotless ı from i."""
    if c == "\u0131":
        return c
    up = c.upper()
    if len(up) == 1 and len(up.lower()) == 1:
        return up.lower()
    low = c.lower()
    return low if len(low) == 1 else c


def _client_key(name):
    return "".join(_fold(c) for c in _collapse_spaces(name))


def same_client(a, b):
    """Whether two names are the same client, as the core decides: equal after
    collapsing white space, ignoring case. Like the core, no Unicode
    normalisation (NFC), so é and e + U+0301 differ."""
    return _client_key(a) == _client_key(b)


def client_suggestions(clients):
    """One entry per client: of folders whose names differ only in case, the
    first (`clients --json` lists the oldest first, the one a run uses)."""
    seen, out = set(), []
    for c in clients:
        k = _client_key(c.get("name", ""))
        if k not in seen:
            seen.add(k)
            out.append(c)
    return out


def client_caption(text, clients):
    """The line under the Client field. clients is None while the list of
    client folders is not available (Google not connected, or the listing
    failed); then nothing is said about whether the folder exists."""
    name, problem = check_client_name(text)
    if problem:
        return problem
    if not name:
        return CLIENT_LAYOUT_HINT
    if clients is None:
        return ""
    for c in clients:
        existing = c.get("name", "")
        if same_client(existing, name):
            return "Existing client folder." if existing == name else 'Uses the existing folder "%s".' % existing
    return "New client: this folder is created on the first run."


def find_core():
    """The core next to the GUI first, then on PATH."""
    env = os.environ.get("SCRIPTCAST_CORE")
    candidates = [env] if env else []
    candidates += [
        os.path.join(HERE, "scriptcast"),
        os.path.join(HERE, "..", "..", "bin", "scriptcast"),  # /usr/share/scriptcast -> /usr/bin
        os.path.join(HERE, "..", "scriptcast"),  # source checkout with a built core
    ]
    for c in candidates:
        if c and os.path.isfile(c) and os.access(c, os.X_OK):
            return os.path.abspath(c)
    return shutil.which("scriptcast")


class CoreResult:
    """A finished core command."""

    def __init__(self, code, events, stderr, crashed=False, cancelled=False):
        self.code = code
        self.events = events
        self.stderr = stderr
        self.crashed = crashed  # killed by a signal (QProcess.CrashExit)
        self.cancelled = cancelled  # Cancel (or quitting) asked it to stop

    @property
    def ok(self):
        return self.code == 0 and not self.crashed

    @property
    def finished(self):
        """Whether the core wrote its final done event (every --json command
        does, whether it succeeded or not)."""
        return any(e.get("type") == "done" for e in self.events)

    def stderr_summary(self):
        """stderr, trimmed and cut to a readable length (a Go crash prints a
        long trace; its first line says what happened)."""
        s = self.stderr.strip()
        return s[:600] + "…" if len(s) > 600 else s

    def unreported_failure(self):
        """For a --json command: why it failed without saying so in an error
        event, or None when the core reported its own outcome. The core may be
        missing (exit 127), unable to start (126), killed, or gone before its
        final done event (a crash). Without this, a run ended with blank steps
        and the reason only in the collapsed log."""
        if self.finished and not self.crashed:
            return None
        if self.cancelled:
            return "Cancelled."
        if self.crashed:
            return "The Scriptcast core stopped unexpectedly (it crashed or was killed). Steps it had not finished did not run."
        if not self.events and self.code in (126, 127) and self.stderr_summary():
            return self.stderr_summary()
        msg = "The Scriptcast core stopped before it finished (exit code %s)." % self.code
        if self.stderr_summary():
            msg += " " + self.stderr_summary()
        return msg

    def results(self):
        return [e.get("data") for e in self.events if e.get("type") == "result"]

    def result(self):
        r = self.results()
        return r[0] if r else None

    def error(self):
        for e in self.events:
            if e.get("type") == "error":
                return e
        return None

    def message(self):
        e = self.error()
        if e and e.get("message"):
            return e["message"]
        if self.crashed:
            return "The Scriptcast core stopped unexpectedly (it crashed or was killed)."
        if self.stderr_summary():
            return self.stderr_summary()
        return "The Scriptcast core exited with code %s" % self.code


class Core(QObject):
    """Runs one core command with QProcess, so the UI never blocks."""

    event = Signal(dict)
    finished = Signal(object)  # CoreResult

    def __init__(self, parent=None):
        super().__init__(parent)
        self.proc = None
        self.buf = b""
        self.events = []
        self.stderr = b""
        self.cancelled = False

    def start(self, args, stdin=None):
        exe = find_core()
        if not exe:
            QTimer.singleShot(0, lambda: self.finished.emit(CoreResult(127, [], "The scriptcast core was not found next to the app or on PATH. Reinstall Scriptcast.")))
            return
        self.proc = QProcess(self)
        self.proc.setProgram(exe)
        self.proc.setArguments(args)
        self.proc.readyReadStandardOutput.connect(self._read)
        self.proc.readyReadStandardError.connect(self._read_err)
        self.proc.finished.connect(self._done)
        self.proc.errorOccurred.connect(self._error)
        self.proc.start()
        if stdin is not None:
            self.proc.write(stdin.encode("utf-8"))
        self.proc.closeWriteChannel()

    def cancel(self):
        self.cancelled = True
        if self.proc and self.proc.state() != QProcess.NotRunning:
            self.proc.terminate()  # SIGTERM: the core cancels within 2 s

    def _read(self):
        self.buf += bytes(self.proc.readAllStandardOutput())
        while b"\n" in self.buf:
            line, self.buf = self.buf.split(b"\n", 1)
            self._line(line)

    def _line(self, line):
        line = line.strip()
        if not line:
            return
        try:
            ev = json.loads(line.decode("utf-8"))
        except (ValueError, UnicodeDecodeError):
            return
        if isinstance(ev, dict) and "type" in ev:
            self.events.append(ev)
            self.event.emit(ev)

    def _read_err(self):
        self.stderr += bytes(self.proc.readAllStandardError())

    def _done(self, code, status):
        self._read()
        if self.buf:
            self._line(self.buf)
            self.buf = b""
        crashed = status != QProcess.NormalExit
        if crashed and code == 0:
            code = 1
        self._read_err()
        self.finished.emit(CoreResult(code, self.events, self.stderr.decode("utf-8", "replace"), crashed=crashed, cancelled=self.cancelled))

    def _error(self, err):
        if err == QProcess.FailedToStart:
            self.finished.emit(CoreResult(126, [], "Cannot start the Scriptcast core: " + self.proc.errorString()))


def run_core(parent, args, on_done, stdin=None, on_event=None):
    core = Core(parent)
    if on_event:
        core.event.connect(on_event)

    def done(res):
        on_done(res)
        core.deleteLater()

    core.finished.connect(done)
    core.start(args, stdin)
    return core


def themed_icon(names, fallback=None):
    for n in names:
        ic = QIcon.fromTheme(n)
        if not ic.isNull():
            return ic
    return fallback or QIcon()


def fmt_int(n):
    return "{:,}".format(n)


def hline():
    f = QFrame()
    f.setFrameShape(QFrame.HLine)
    f.setFrameShadow(QFrame.Sunken)
    return f


class StepRow(QWidget):
    SYMBOLS = {"pending": "○", "running": "◌", "done": "✔", "failed": "✖", "skipped": "–"}
    ICONS = {
        "done": ["emblem-success", "dialog-ok-apply", "checkmark"],
        "failed": ["dialog-error", "emblem-error"],
        "running": ["view-refresh", "process-working"],
        "skipped": ["list-remove"],
    }

    def __init__(self, title):
        super().__init__()
        self.icon = QLabel()
        self.icon.setFixedWidth(22)
        self.icon.setAlignment(Qt.AlignCenter)
        self.title = QLabel(title)
        self.detail = QLabel()
        self.detail.setWordWrap(True)
        self.detail.setStyleSheet("color: palette(placeholder-text);")
        self.bar = QProgressBar()
        self.bar.setRange(0, 1000)
        self.bar.setMaximumWidth(260)
        self.bar.setTextVisible(False)
        self.bar.hide()
        text = QVBoxLayout()
        text.setSpacing(2)
        text.addWidget(self.title)
        text.addWidget(self.detail)
        text.addWidget(self.bar)
        lay = QHBoxLayout(self)
        lay.setContentsMargins(0, 2, 0, 2)
        lay.addWidget(self.icon, 0, Qt.AlignTop)
        lay.addLayout(text, 1)
        self.set("pending", "")

    def set(self, state, detail, progress=None):
        self.state = state
        ic = themed_icon(self.ICONS.get(state, []))
        if ic.isNull():
            self.icon.setText(self.SYMBOLS.get(state, "○"))
            color = {"done": "#2e7d32", "failed": "#c62828"}.get(state)
            self.icon.setStyleSheet("color: %s; font-weight: bold;" % color if color else "")
        else:
            self.icon.setPixmap(ic.pixmap(QSize(16, 16)))
        if detail is not None:
            self.detail.setText(detail)
            self.detail.setVisible(bool(detail))
        if state == "running" and progress:
            self.bar.setValue(int(progress * 1000))
            self.bar.show()
        else:
            self.bar.hide()


class ResultBox(QGroupBox):
    def __init__(self, r):
        title = r.get("title", "")
        if r.get("client"):
            title = "%s / %s" % (r["client"], title)
        super().__init__(title)
        lay = QVBoxLayout(self)
        if r.get("dry_run"):
            lay.addWidget(QLabel("Check only: %s characters · %s requests · voice %s · model %s" % (
                fmt_int(r.get("characters", 0)), r.get("requests", 0), r.get("voice", ""), r.get("model", ""))))
        url = r.get("folder_url")
        if url:
            link = QLabel('<a href="%s">%s</a>' % (url, url))
            link.setOpenExternalLinks(True)
            link.setTextInteractionFlags(Qt.TextBrowserInteraction)
            lay.addWidget(link)
            row = QHBoxLayout()
            copy = QPushButton(themed_icon(["edit-copy"]), "Copy link")
            copy.clicked.connect(lambda: QGuiApplication.clipboard().setText(url))
            openb = QPushButton(themed_icon(["internet-web-browser", "applications-internet"]), "Open in browser")
            openb.clicked.connect(lambda: QDesktopServices.openUrl(QUrl(url)))
            row.addWidget(copy)
            row.addWidget(openb)
            mp3 = r.get("mp3_path")
            if mp3:
                show = QPushButton(themed_icon(["folder-open", "document-open-folder"]), "Show MP3 in folder")
                show.clicked.connect(lambda: QDesktopServices.openUrl(QUrl.fromLocalFile(os.path.dirname(mp3))))
                row.addWidget(show)
            row.addStretch(1)
            lay.addLayout(row)
        sharing = r.get("sharing") or []
        if sharing:
            parts = []
            for g in sharing:
                who = "anyone with the link" if g.get("type") == "anyone" else g.get("email_address", "")
                parts.append("%s (failed)" % who if g.get("error") else "%s can view" % who)
            s = QLabel("Shared: " + "; ".join(parts))
            s.setWordWrap(True)
            lay.addWidget(s)
        for d in r.get("deliveries") or []:
            channel = "WhatsApp" if d.get("channel") == "whatsapp" else "Email"
            status = d.get("status")
            text = {"sent": "sent", "opened": "opened, press Send"}.get(status, "%s · %s" % (status, d.get("detail", "")))
            lab = QLabel("%s %s: %s" % (channel, d.get("to", ""), text))
            lab.setWordWrap(True)
            lab.setTextInteractionFlags(Qt.TextSelectableByMouse)
            if status == "failed":
                lab.setStyleSheet("color: #c62828;")
            lay.addWidget(lab)


class DropList(QListWidget):
    dropped = Signal(list)

    def __init__(self):
        super().__init__()
        self.setAcceptDrops(True)
        self.setMinimumHeight(90)
        self.setSelectionMode(QListWidget.ExtendedSelection)

    def dragEnterEvent(self, e):
        if e.mimeData().hasUrls():
            e.acceptProposedAction()

    def dragMoveEvent(self, e):
        if e.mimeData().hasUrls():
            e.acceptProposedAction()

    def dropEvent(self, e):
        paths = [u.toLocalFile() for u in e.mimeData().urls() if u.isLocalFile() and u.toLocalFile().lower().endswith(".txt")]
        if paths:
            self.dropped.emit(paths)
            e.acceptProposedAction()


class MainWindow(QMainWindow):
    def __init__(self):
        super().__init__()
        self.setWindowTitle(APP_NAME)
        self.setWindowIcon(app_icon())
        self.previews = []  # parse results, in list order
        self.status = None
        self.config = None
        self.credits = None
        self.wa_prefill = ""
        self.em_prefill = ""
        # Client folders from `clients --json`; clients_loaded is False while
        # the list is not available (Google not connected, or it failed).
        self.clients = []
        self.clients_loaded = False
        self.clients_busy = False
        self.clients_requests = 0
        self.run_core = None
        self.job_count = 0
        self.current_job = None
        self.settings = None
        self._build()
        self._menus()
        # However the app ends (Quit, the last window, a session ending), the
        # core must not go on running a voiceover nobody will see.
        app = QApplication.instance()
        if app:
            app.aboutToQuit.connect(self._about_to_quit)

    def _about_to_quit(self):
        self.stop_cores(wait_ms=3000)

    # Layout -------------------------------------------------------------

    def _build(self):
        body = QWidget()
        lay = QVBoxLayout(body)
        lay.setSpacing(12)

        self.banner = QLabel()
        self.banner.setWordWrap(True)
        self.banner.setStyleSheet("background: rgba(255,152,0,0.15); padding: 8px; border-radius: 6px;")
        self.banner.hide()
        lay.addWidget(self.banner)

        # First run: say what is missing, with a way into Settings.
        self.setup = QFrame()
        self.setup.setStyleSheet("QFrame#setup { background: rgba(61,174,233,0.12); border-radius: 6px; }")
        self.setup.setObjectName("setup")
        srow = QHBoxLayout(self.setup)
        self.setup_text = QLabel()
        self.setup_text.setWordWrap(True)
        srow.addWidget(self.setup_text, 1)
        setup_btn = QPushButton(themed_icon(["configure", "preferences-system"]), "Open Settings")
        setup_btn.clicked.connect(lambda: self.open_settings(0))
        srow.addWidget(setup_btn, 0, Qt.AlignVCenter)
        self.setup.hide()
        lay.addWidget(self.setup)

        # 1. Scripts
        head = QHBoxLayout()
        h = QLabel("<b>Scripts</b>")
        head.addWidget(h)
        head.addStretch(1)
        self.open_btn = QPushButton(themed_icon(["document-open"]), "Open…")
        self.open_btn.clicked.connect(self.open_files)
        self.remove_btn = QPushButton(themed_icon(["list-remove"]), "Remove")
        self.remove_btn.clicked.connect(self.remove_selected)
        self.clear_btn = QPushButton(themed_icon(["edit-clear-all", "edit-clear"]), "Clear")
        self.clear_btn.clicked.connect(self.clear_scripts)
        for b in (self.open_btn, self.remove_btn, self.clear_btn):
            head.addWidget(b)
        # Settings is also in the menu bar, but Plasma's global menu (and
        # some window styles) hide that, so it gets a visible button.
        head.addSpacing(12)
        self.settings_btn = QPushButton(themed_icon(["configure", "preferences-system"]), "Settings")
        self.settings_btn.setToolTip("Accounts, WhatsApp, Email and General settings (Ctrl+,)")
        self.settings_btn.clicked.connect(lambda: self.open_settings(0))
        head.addWidget(self.settings_btn)
        lay.addLayout(head)
        self.list = DropList()
        self.list.dropped.connect(self.add_files)
        self.list.setToolTip("Drop .txt scripts here")
        lay.addWidget(self.list)
        self.drop_hint = QLabel("Drop .txt scripts on the list, or choose Open…")
        self.drop_hint.setStyleSheet("color: palette(placeholder-text);")
        lay.addWidget(self.drop_hint)

        # Client: every script in the run is filed under this client's Drive
        # folder. Typed fresh each session: it is never saved, so a new
        # client cannot inherit the last one's name.
        lay.addWidget(QLabel("<b>Client</b>"))
        self.client = QComboBox()
        self.client.setEditable(True)
        self.client.setInsertPolicy(QComboBox.NoInsert)
        self.client.lineEdit().setPlaceholderText("Client name, e.g. Acme Media")
        self.client.setToolTip("Every script in this run goes into this client's Drive folder")
        # Suggest in a popup: inline completion would turn "Acme" into
        # "Acme Media" without the user noticing.
        completer = QCompleter(self.client.model(), self.client)
        completer.setCaseSensitivity(Qt.CaseInsensitive)
        completer.setCompletionMode(QCompleter.PopupCompletion)
        self.client.setCompleter(completer)
        self.client.editTextChanged.connect(self._client_changed)
        lay.addWidget(self.client)
        self.client_hint = QLabel()
        self.client_hint.setTextFormat(Qt.PlainText)
        self.client_hint.setWordWrap(True)
        self.client_hint.setStyleSheet("color: palette(placeholder-text);")
        lay.addWidget(self.client_hint)

        # 2. Voice and model
        grid = QGridLayout()
        self.voice = QComboBox()
        self.voice.addItem("From file", "")
        self.model = QComboBox()
        self.model.addItem("From file", "")
        grid.addWidget(QLabel("Voice"), 0, 0)
        grid.addWidget(self.voice, 0, 1)
        grid.addWidget(QLabel("Model"), 0, 2)
        grid.addWidget(self.model, 0, 3)
        grid.setColumnStretch(1, 1)
        grid.setColumnStretch(3, 1)
        lay.addLayout(grid)

        # 3. Recipients
        rec = QGroupBox("Send the folder link to")
        form = QFormLayout(rec)
        self.whatsapp = QLineEdit()
        self.whatsapp.setPlaceholderText("+8801712345678, …")
        self.email = QLineEdit()
        self.email.setPlaceholderText("editor@example.com, …")
        form.addRow("WhatsApp", self.whatsapp)
        form.addRow("Email", self.email)
        lay.addWidget(rec)

        # 4 and 5. Estimate, Check, Run, Cancel
        row = QHBoxLayout()
        self.estimate = QLabel()
        self.estimate.setStyleSheet("color: palette(placeholder-text);")
        row.addWidget(self.estimate, 1)
        self.check_btn = QPushButton("Check")
        self.check_btn.clicked.connect(lambda: self.run(dry=True))
        self.run_btn = QPushButton(themed_icon(["media-playback-start"]), "Run")
        self.run_btn.setDefault(True)
        self.run_btn.clicked.connect(lambda: self.run(dry=False))
        self.cancel_btn = QPushButton(themed_icon(["process-stop"]), "Cancel")
        self.cancel_btn.clicked.connect(self.cancel)
        self.cancel_btn.hide()
        for b in (self.check_btn, self.run_btn, self.cancel_btn):
            row.addWidget(b)
        lay.addLayout(row)

        # 6. Step rows
        self.job_label = QLabel()
        self.job_label.hide()
        lay.addWidget(self.job_label)
        self.steps = {}
        for key, title in STEPS:
            w = StepRow(title)
            self.steps[key] = w
            lay.addWidget(w)
        self.auth_link = QLabel()
        self.auth_link.setOpenExternalLinks(True)
        self.auth_link.hide()
        lay.addWidget(self.auth_link)

        # Errors with their fixes
        self.errors_box = QWidget()
        self.errors_lay = QVBoxLayout(self.errors_box)
        self.errors_lay.setContentsMargins(0, 0, 0, 0)
        lay.addWidget(self.errors_box)

        # 7. Results
        self.results_box = QWidget()
        self.results_lay = QVBoxLayout(self.results_box)
        self.results_lay.setContentsMargins(0, 0, 0, 0)
        lay.addWidget(self.results_box)

        # Log, collapsible
        self.log_toggle = QToolButton()
        self.log_toggle.setText("Log")
        self.log_toggle.setCheckable(True)
        self.log_toggle.setToolButtonStyle(Qt.ToolButtonTextBesideIcon)
        self.log_toggle.setArrowType(Qt.RightArrow)
        self.log_toggle.toggled.connect(self._toggle_log)
        lay.addWidget(self.log_toggle)
        self.log = QPlainTextEdit()
        self.log.setReadOnly(True)
        self.log.setMaximumBlockCount(2000)
        self.log.setMinimumHeight(140)
        self.log.hide()
        lay.addWidget(self.log)
        lay.addStretch(1)

        scroll = QScrollArea()
        scroll.setWidgetResizable(True)
        scroll.setFrameShape(QFrame.NoFrame)
        scroll.setWidget(body)
        self.setCentralWidget(scroll)
        self.resize(680, 920)
        self._client_changed()

    def _menus(self):
        m = self.menuBar().addMenu("&File")
        a = QAction(themed_icon(["document-open"]), "&Open…", self)
        a.setShortcut(QKeySequence.Open)
        a.triggered.connect(self.open_files)
        m.addAction(a)
        self.open_action = a
        q = QAction(themed_icon(["application-exit"]), "&Quit", self)
        q.setShortcut(QKeySequence.Quit)
        q.triggered.connect(self.close)
        m.addAction(q)
        s = self.menuBar().addMenu("&Settings")
        c = QAction(themed_icon(["configure", "preferences-system"]), "&Configure Scriptcast…", self)
        c.setShortcut(QKeySequence.Preferences)
        c.triggered.connect(lambda: self.open_settings(0))
        s.addAction(c)

    def _toggle_log(self, on):
        self.log.setVisible(on)
        self.log_toggle.setArrowType(Qt.DownArrow if on else Qt.RightArrow)

    # Data ----------------------------------------------------------------

    def refresh(self, with_clients=False):
        """Status and settings. with_clients (on launch) also lists the client
        folders when Google is connected."""
        run_core(self, ["status", "--json"], lambda res: self._got_status(res, with_clients))
        run_core(self, ["config", "show", "--json"], self._got_config)

    def _got_status(self, res, with_clients=False):
        if not res.ok:
            self.append_log("Could not read the status: " + res.message())
            why = res.unreported_failure()
            if why:  # the core can't run at all: every action would fail
                self.banner.setText(why)
                self.banner.show()
            return
        self.status = res.result()
        warn = self.status.get("secrets_warning")
        if warn:
            self.banner.setText(warn + ". " + (self.status.get("secrets_detail") or ""))
            self.banner.show()
        else:
            self.banner.hide()
        connected = self.status.get("connected", {})
        missing = []
        if not connected.get("elevenlabs"):
            missing.append("add your ElevenLabs API key")
        if not connected.get("google"):
            missing.append("connect Google Drive")
        if missing:
            self.setup_text.setText("To start, " + " and ".join(missing) + " in Settings → Accounts.")
            self.setup.show()
        else:
            self.setup.hide()
        if connected.get("elevenlabs"):
            self.load_voices()
        if with_clients and connected.get("google"):
            self.refresh_clients()
        if self.settings:
            self.settings.update_status(self.status)

    def _got_config(self, res):
        if res.ok:
            self.config = res.result()
            if self.settings:
                self.settings.load(self.config)

    def load_voices(self):
        run_core(self, ["voices", "--json"], self._got_voices)
        run_core(self, ["models", "--json"], self._got_models)
        run_core(self, ["quota", "--json"], self._got_quota)

    def _got_voices(self, res):
        if not res.ok:
            self.append_log("Could not load voices: " + res.message())
            return
        current = self.voice.currentData()
        self.voice.clear()
        self.voice.addItem("From file", "")
        self.voice.insertSeparator(1)
        for v in (res.result() or {}).get("voices", []):
            self.voice.addItem(v.get("name", ""), v.get("voice_id", ""))
        i = self.voice.findData(current)
        self.voice.setCurrentIndex(max(i, 0))

    def _got_models(self, res):
        if not res.ok:
            return
        current = self.model.currentData()
        self.model.clear()
        self.model.addItem("From file", "")
        self.model.insertSeparator(1)
        for m in (res.result() or {}).get("models", []):
            self.model.addItem(m.get("name", ""), m.get("model_id", ""))
        i = self.model.findData(current)
        self.model.setCurrentIndex(max(i, 0))

    def _got_quota(self, res):
        d = res.result() or {}
        self.credits = d.get("characters_left") if d.get("available") else None
        self._update_estimate()

    # Client --------------------------------------------------------------

    def refresh_clients(self):
        """Lists the client folders for the Client field. A failure empties the
        list and adds a log line; there is no error box."""
        self.clients_requests += 1
        seq = self.clients_requests
        self.clients_busy = True

        def done(res):
            if seq != self.clients_requests:
                return  # a newer listing is on its way
            self.clients_busy = False
            data = res.result() if res.ok else None
            listed = data.get("clients") if isinstance(data, dict) else None
            if not isinstance(listed, list):
                self.append_log("Could not load the client folders: " + res.message())
                self.set_clients(None)
                return
            self.set_clients([c for c in listed if isinstance(c, dict) and c.get("name")])

        run_core(self, ["clients", "--json"], done)

    def set_clients(self, clients):
        """The client folders in Drive; None when the list is not available."""
        self.clients = list(clients or [])
        self.clients_loaded = clients is not None
        text = self.client.currentText()
        self.client.blockSignals(True)
        self.client.clear()
        for c in client_suggestions(self.clients):
            self.client.addItem(c.get("name", ""), c.get("id", ""))
        # Filling the list must not pick a client for the user.
        self.client.setCurrentIndex(-1)
        self.client.setEditText(text)
        self.client.blockSignals(False)
        self._client_changed()

    def client_name(self):
        """The client name as the core will use it; "" while it is empty or
        one the core would refuse."""
        return check_client_name(self.client.currentText())[0]

    def _client_changed(self, *_):
        hint = client_caption(self.client.currentText(), self.clients if self.clients_loaded else None)
        self.client_hint.setText(hint)
        self.client_hint.setVisible(bool(hint))
        self._update_buttons()

    # Scripts -------------------------------------------------------------

    def open_files(self):
        if self.run_core:
            return
        paths, _ = QFileDialog.getOpenFileNames(self, "Open scripts", os.path.expanduser("~"), "Scripts (*.txt);;All files (*)")
        if paths:
            self.add_files(paths)

    def add_files(self, paths):
        if self.run_core:
            return  # not during a run (Open… and the list are disabled too)
        known = {p["file"] for p in self.previews}
        paths = [os.path.abspath(p) for p in paths if os.path.abspath(p) not in known]
        if not paths:
            return
        run_core(self, ["parse", "--json", "--"] + paths, self._parsed)

    def _parsed(self, res):
        for p in res.results():
            if p and p["file"] not in {x["file"] for x in self.previews}:
                self.previews.append(p)
        for e in res.events:
            if e.get("type") == "error":
                self.show_error(e)
        why = res.unreported_failure()
        if why:
            self.show_error({"message": why})
            self.append_log("Error: " + why)
            self._log_stderr(res)
        self._refresh_list()

    def remove_selected(self):
        if self.run_core:
            return
        rows = sorted({self.list.row(i) for i in self.list.selectedItems()}, reverse=True)
        for r in rows:
            del self.previews[r]
        self._refresh_list()

    def clear_scripts(self):
        if self.run_core:
            return
        self.previews = []
        self._refresh_list()

    def _refresh_list(self):
        self.list.clear()
        for p in self.previews:
            parts = ["%s characters" % fmt_int(p.get("characters", 0))]
            v = p.get("effective_voice")
            parts.append("voice " + v if v else "no voice set")
            rcpt = (p.get("whatsapp") or []) + (p.get("email") or [])
            if rcpt:
                parts.append("to " + ", ".join(rcpt))
            text = p.get("title", "") + "\n" + " · ".join(parts)
            for w in p.get("warnings") or []:
                text += "\n⚠ " + w
            item = QListWidgetItem(themed_icon(["text-plain", "text-x-generic"]), text)
            item.setToolTip(p.get("file", ""))
            self.list.addItem(item)
        self._prefill()
        self._update_estimate()
        self._update_buttons()

    def _prefill(self):
        wa = {", ".join(p.get("whatsapp") or []) for p in self.previews}
        em = {", ".join(p.get("email") or []) for p in self.previews}
        new_wa = wa.pop() if len(wa) == 1 else ""
        new_em = em.pop() if len(em) == 1 else ""
        if self.whatsapp.text() == self.wa_prefill:
            self.whatsapp.setText(new_wa)
        if self.email.text() == self.em_prefill:
            self.email.setText(new_em)
        self.wa_prefill, self.em_prefill = new_wa, new_em
        differ = len({(", ".join(p.get("whatsapp") or []), ", ".join(p.get("email") or [])) for p in self.previews}) > 1
        self.whatsapp.setPlaceholderText("From each script" if differ else "+8801712345678, …")
        self.email.setPlaceholderText("From each script" if differ else "editor@example.com, …")

    def _update_estimate(self):
        if not self.previews:
            self.estimate.setText("")
            return
        chars = sum(p.get("characters", 0) for p in self.previews)
        reqs = sum(p.get("requests", 0) for p in self.previews)
        s = "%s characters · %d request%s" % (fmt_int(chars), reqs, "" if reqs == 1 else "s")
        if self.credits is not None:
            s += " · %s credits left" % fmt_int(self.credits)
        self.estimate.setText(s)

    def _update_buttons(self):
        running = self.run_core is not None
        has = bool(self.previews)
        client = bool(self.client_name())
        self.run_btn.setVisible(not running)
        self.check_btn.setVisible(not running)
        self.cancel_btn.setVisible(running)
        self.run_btn.setEnabled(has and client)
        self.check_btn.setEnabled(has and client)
        self.run_btn.setToolTip("Make the voiceovers, file them in Drive and send the links" if client else "Type the client name")
        self.check_btn.setToolTip("Check the scripts, voice and connections without spending credits" if client else "Type the client name")
        # The list is the run's job list: it can't change mid-run.
        for w in (self.open_btn, self.remove_btn, self.clear_btn, self.client, self.voice, self.model, self.whatsapp, self.email, self.list):
            w.setEnabled(not running)
        if hasattr(self, "open_action"):
            self.open_action.setEnabled(not running)
        self.drop_hint.setVisible(not has)

    # Run -----------------------------------------------------------------

    def run_args(self, dry):
        args = ["run", "--json"]
        if dry:
            args.append("--dry-run")
        if self.voice.currentData():
            args += ["--voice", self.voice.currentData()]
        if self.model.currentData():
            args += ["--model", self.model.currentData()]
        if self.whatsapp.text() != self.wa_prefill:
            args.append("--whatsapp=" + self.whatsapp.text())
        if self.email.text() != self.em_prefill:
            args.append("--email=" + self.email.text())
        client = self.client_name()
        if client:
            args.append("--client=" + client)
        args.append("--")
        args += [p["file"] for p in self.previews]
        return args

    def run(self, dry=False):
        if self.run_core or not self.previews or not self.client_name():
            return
        self._clear_run()
        self.job_count = len(self.previews)
        self.append_log("Running %d script%s" % (self.job_count, "" if self.job_count == 1 else "s"))
        self.run_core = run_core(self, self.run_args(dry), lambda res: self._run_done(res, dry), on_event=self._run_event)
        self._update_buttons()

    def cancel(self):
        if self.run_core:
            self.append_log("Cancelling…")
            self.run_core.cancel()

    def _clear_run(self):
        for w in self.steps.values():
            w.set("pending", "")
        for lay in (self.errors_lay, self.results_lay):
            while lay.count():
                it = lay.takeAt(0)
                if it.widget():
                    it.widget().deleteLater()
        self.current_job = None
        self.job_label.hide()
        self.auth_link.hide()

    def _run_event(self, ev):
        t = ev.get("type")
        job = ev.get("job")
        if t == "step":
            if job is not None and job != self.current_job:
                self.current_job = job
                for w in self.steps.values():
                    w.set("pending", "")
                if self.job_count > 1:
                    title = self.previews[job]["title"] if job < len(self.previews) else ""
                    self.job_label.setText("Script %d of %d: %s" % (job + 1, self.job_count, title))
                    self.job_label.show()
            row = self.steps.get(ev.get("step"))
            if row:
                row.set(ev.get("state", "pending"), ev.get("message") or None, ev.get("progress"))
        elif t == "error":
            self.show_error(ev)
            self.append_log("Error: " + (ev.get("message") or ""), job)
        elif t == "warning":
            self.append_log("Warning: " + (ev.get("message") or ""), job)
        elif t == "log":
            self.append_log(ev.get("message") or "", job)
        elif t == "result":
            self.results_lay.addWidget(ResultBox(ev.get("data") or {}))
        elif t == "auth_url":
            self.auth_link.setText('<a href="%s">Open the Google sign-in page</a>' % ev.get("url"))
            self.auth_link.show()

    def _run_done(self, res, dry):
        why = res.unreported_failure()
        if why:
            # The core is missing, could not start, was killed or crashed:
            # it reported nothing, so say so here.
            for w in self.steps.values():
                if w.state == "running":
                    w.set("failed", None)
            self.show_error({"message": why})
            self.append_log("Error: " + why)
            self._log_stderr(res)
        elif not res.ok and not any(e.get("type") == "error" for e in res.events):
            self.show_error({"message": res.message()})
        self.run_core = None
        self._update_buttons()
        if not dry and self.status and self.status.get("connected", {}).get("elevenlabs"):
            run_core(self, ["quota", "--json"], self._got_quota)
        if not dry:
            self.refresh_clients()  # a new client folder may exist now

    def show_error(self, ev):
        box = QFrame()
        box.setStyleSheet("QFrame { background: rgba(198,40,40,0.08); border-radius: 6px; }")
        lay = QHBoxLayout(box)
        icon = QLabel()
        ic = themed_icon(["dialog-error"])
        if ic.isNull():
            icon.setText("✖")
        else:
            icon.setPixmap(ic.pixmap(QSize(16, 16)))
        lay.addWidget(icon, 0, Qt.AlignTop)
        text = ev.get("message") or "Failed"
        job = ev.get("job")
        if job is not None and self.job_count > 1 and job < len(self.previews):
            text = "Script %d (%s): %s" % (job + 1, self.previews[job]["title"], text)
        msg = QLabel(text)
        msg.setWordWrap(True)
        msg.setTextInteractionFlags(Qt.TextSelectableByMouse)
        lay.addWidget(msg, 1)
        fix = FIXES.get(ev.get("code") or "")
        if fix:
            b = QPushButton(fix[0])
            target = fix[1]
            if target == "reconnect":
                b.clicked.connect(lambda: self.open_settings(0, connect=True))
            else:
                b.clicked.connect(lambda: self.open_settings(target))
            lay.addWidget(b, 0, Qt.AlignTop)
        self.errors_lay.addWidget(box)

    def _log_stderr(self, res):
        """Puts what the core wrote on stderr into the log (a crash's trace)."""
        lines = [l for l in res.stderr.splitlines() if l.strip()]
        for line in lines[:40]:
            self.append_log("core: " + line)
        if len(lines) > 40:
            self.append_log("core: … %d more lines" % (len(lines) - 40))

    def stop_cores(self, wait_ms=0):
        """Stops the run and any Settings action: SIGTERM, which the core
        turns into a clean cancel. Called when the app quits, so a run does
        not go on spending credits with no window to show it."""
        cores = [self.run_core, self.settings.busy_core if self.settings else None]
        cores = [c for c in cores if c]
        for c in cores:
            c.cancel()
        for c in cores:
            if wait_ms and c.proc:
                c.proc.waitForFinished(wait_ms)

    def append_log(self, line, job=None):
        if job is not None and self.job_count > 1:
            line = "[script %d] %s" % (job + 1, line)
        self.log.appendPlainText(line)

    # Settings ------------------------------------------------------------

    def open_settings(self, tab=0, connect=False):
        if not self.settings:
            self.settings = SettingsDialog(self)
        self.settings.tabs.setCurrentIndex(tab)
        if self.status:
            self.settings.update_status(self.status)
        if self.config:
            self.settings.load(self.config)
        self.settings.show()
        self.settings.raise_()
        self.settings.activateWindow()
        if connect:
            self.settings.connect_google()

    def closeEvent(self, e):
        if self.run_core:
            if QMessageBox.question(self, APP_NAME, "A run is in progress. Cancel it and quit?") != QMessageBox.Yes:
                e.ignore()
                return
        self.stop_cores(wait_ms=3000)
        e.accept()


class SettingsDialog(QDialog):
    """Accounts, WhatsApp, Email, General. Secrets go to the core on stdin
    and are never shown again; fields only say whether one is stored."""

    def __init__(self, main):
        super().__init__(main)
        self.main = main
        self.setWindowTitle("Configure Scriptcast")
        self.setWindowIcon(app_icon())
        self.busy_core = None
        self.tabs = QTabWidget()
        self.tabs.addTab(self._accounts(), themed_icon(["user-identity", "system-users"]), "Accounts")
        self.tabs.addTab(self._whatsapp(), themed_icon(["mail-message", "im-user"]), "WhatsApp")
        self.tabs.addTab(self._email(), themed_icon(["mail-send", "internet-mail"]), "Email")
        self.tabs.addTab(self._general(), themed_icon(["configure", "preferences-system"]), "General")
        self.notice = QLabel()
        self.notice.setWordWrap(True)
        self.notice.setTextInteractionFlags(Qt.TextSelectableByMouse)
        buttons = QDialogButtonBox(QDialogButtonBox.Close)
        buttons.rejected.connect(self.close)
        lay = QVBoxLayout(self)
        lay.addWidget(self.tabs)
        lay.addWidget(self.notice)
        lay.addWidget(buttons)
        self.resize(600, 520)

    # Helpers -------------------------------------------------------------

    def secret_row(self, name, prompt):
        w = QWidget()
        h = QHBoxLayout(w)
        h.setContentsMargins(0, 0, 0, 0)
        edit = QLineEdit()
        edit.setEchoMode(QLineEdit.Password)
        edit.setPlaceholderText(prompt)
        save = QPushButton("Save")
        remove = QPushButton("Remove")
        save.clicked.connect(lambda: self.save_secret(name, edit))
        remove.clicked.connect(lambda: self.action(["secret", "delete", name], "Removed.", refresh=True))
        h.addWidget(edit, 1)
        h.addWidget(save)
        h.addWidget(remove)
        w.edit, w.remove, w.prompt = edit, remove, prompt
        self.secret_rows[name] = w
        return w

    def hint(self, text):
        lab = QLabel(text)
        lab.setWordWrap(True)
        lab.setStyleSheet("color: palette(placeholder-text);")
        return lab

    def set_notice(self, text, error=False):
        self.notice.setText(text)
        self.notice.setStyleSheet("color: #c62828;" if error else "")

    def action(self, args, success, stdin=None, refresh=False, on_result=None, on_event=None):
        if self.busy_core:
            return
        self.set_notice("Working…")

        def done(res):
            self.busy_core = None
            if res.ok:
                msg = success(res) if callable(success) else success
                self.set_notice(msg)
            else:
                self.set_notice(res.message(), error=True)
            if on_result:
                on_result(res)
            if refresh:
                self.main.refresh()

        self.busy_core = run_core(self, args, done, stdin=stdin, on_event=on_event)

    def save_secret(self, name, edit):
        value = edit.text().strip()
        edit.clear()
        if value:
            self.action(["secret", "set", name], "Saved in the keychain.", stdin=value, refresh=True)

    def save_config(self, pairs):
        args = ["config", "set"] + ["%s=%s" % (k, v) for k, v in sorted(pairs.items())]
        self.action(args, "Saved.", refresh=True)

    # Tabs ----------------------------------------------------------------

    def _accounts(self):
        self.secret_rows = {}
        w = QWidget()
        lay = QVBoxLayout(w)
        el = QGroupBox("ElevenLabs")
        f = QFormLayout(el)
        f.addRow("API key", self.secret_row("elevenlabs_api_key", "Paste the API key"))
        test = QPushButton("Test the key")
        test.clicked.connect(lambda: self.action(["voices", "--json"], lambda r: "The key works: %d voices." % len((r.result() or {}).get("voices", [])), refresh=True))
        f.addRow("", test)
        f.addRow(self.hint("Use a restricted key: text-to-speech, voices read, user read."))
        lay.addWidget(el)

        g = QGroupBox("Google Drive")
        f = QFormLayout(g)
        self.google_state = QLabel("Not connected")
        f.addRow("Status", self.google_state)
        row = QHBoxLayout()
        self.connect_btn = QPushButton(themed_icon(["network-connect"]), "Connect Google Drive")
        self.connect_btn.clicked.connect(self.connect_google)
        self.disconnect_btn = QPushButton(themed_icon(["network-disconnect"]), "Disconnect")
        self.disconnect_btn.clicked.connect(self.disconnect_google)
        row.addWidget(self.connect_btn)
        row.addWidget(self.disconnect_btn)
        row.addStretch(1)
        f.addRow(row)
        self.client_state = QLabel("None")
        imp = QPushButton("Import client_secret.json…")
        imp.clicked.connect(self.import_client)
        f.addRow("OAuth client", self.client_state)
        f.addRow("", imp)
        self.full_access = QCheckBox("Full Drive access")
        self.full_access.toggled.connect(lambda on: self.loading or self.save_config({"drive_full_access": "true" if on else "false"}))
        f.addRow(self.full_access)
        f.addRow(self.hint("Off: Scriptcast sees only the folders and files it creates. On needs reconnecting, and Google verification for public use."))
        self.auth_link = QLabel()
        self.auth_link.setOpenExternalLinks(True)
        f.addRow(self.auth_link)
        lay.addWidget(g)
        lay.addStretch(1)
        self.loading = False
        return w

    def _whatsapp(self):
        w = QWidget()
        f = QFormLayout(w)
        self.wa_mode = QComboBox()
        self.wa_mode.addItem("Click-to-chat (you press Send)", "click_to_chat")
        self.wa_mode.addItem("Automatic (WhatsApp Cloud API)", "cloud_api")
        f.addRow("Mode", self.wa_mode)
        self.wa_phone_id = QLineEdit()
        self.wa_template = QLineEdit()
        self.wa_lang = QLineEdit()
        self.wa_version = QLineEdit()
        f.addRow("Phone number ID", self.wa_phone_id)
        f.addRow("Token", self.secret_row("whatsapp_token", "Permanent System User token"))
        f.addRow("Template", self.wa_template)
        f.addRow("Template language", self.wa_lang)
        f.addRow("Graph API version", self.wa_version)
        save = QPushButton("Save")
        save.clicked.connect(lambda: self.save_config({
            "whatsapp_mode": self.wa_mode.currentData(), "wa_phone_number_id": self.wa_phone_id.text().strip(),
            "wa_template": self.wa_template.text().strip(), "wa_template_lang": self.wa_lang.text().strip(),
            "wa_api_version": self.wa_version.text().strip(),
        }))
        f.addRow("", save)
        f.addRow(hline())
        self.wa_test = QLineEdit()
        self.wa_test.setPlaceholderText("Your number, e.g. +8801712345678")
        tb = QPushButton("Send test")
        tb.clicked.connect(lambda: self.wa_test.text().strip() and self.action(
            ["test", "whatsapp", self.wa_test.text().strip(), "--json"],
            lambda r: "WhatsApp is open with a test message: press Send." if (r.result() or {}).get("status") == "opened" else "WhatsApp accepted the test message. Check the phone."))
        row = QHBoxLayout()
        row.addWidget(self.wa_test, 1)
        row.addWidget(tb)
        f.addRow("Send test", row)
        f.addRow(self.hint("Save first: the test uses the saved settings."))
        self.wa_mode.currentIndexChanged.connect(self._wa_mode_changed)
        return w

    def _wa_mode_changed(self):
        cloud = self.wa_mode.currentData() == "cloud_api"
        for wid in (self.wa_phone_id, self.wa_template, self.wa_lang, self.wa_version, self.secret_rows["whatsapp_token"]):
            wid.setEnabled(cloud)

    def _email(self):
        w = QWidget()
        f = QFormLayout(w)
        self.em_mode = QComboBox()
        self.em_mode.addItem("Drive share invite (no setup)", "drive_invite")
        self.em_mode.addItem("My mail server (SMTP)", "smtp")
        f.addRow("Mode", self.em_mode)
        self.smtp_host = QLineEdit()
        self.smtp_port = QSpinBox()
        self.smtp_port.setRange(1, 65535)
        self.smtp_user = QLineEdit()
        self.smtp_from = QLineEdit()
        self.smtp_from.setPlaceholderText("Agency <you@example.com>")
        f.addRow("Host", self.smtp_host)
        f.addRow("Port", self.smtp_port)
        f.addRow("User", self.smtp_user)
        f.addRow("Password", self.secret_row("smtp_password", "App password"))
        f.addRow("From", self.smtp_from)
        save = QPushButton("Save")
        save.clicked.connect(lambda: self.save_config({
            "email_mode": self.em_mode.currentData(), "smtp_host": self.smtp_host.text().strip(),
            "smtp_port": str(self.smtp_port.value()), "smtp_user": self.smtp_user.text().strip(),
            "smtp_from": self.smtp_from.text().strip(),
        }))
        f.addRow("", save)
        f.addRow(hline())
        self.em_test = QLineEdit()
        self.em_test.setPlaceholderText("Address")
        tb = QPushButton("Send test")
        tb.clicked.connect(lambda: self.em_test.text().strip() and self.action(
            ["test", "email", self.em_test.text().strip(), "--json"], "Sent a test email."))
        row = QHBoxLayout()
        row.addWidget(self.em_test, 1)
        row.addWidget(tb)
        f.addRow("Send test", row)
        self.em_mode.currentIndexChanged.connect(self._em_mode_changed)
        return w

    def _em_mode_changed(self):
        smtp = self.em_mode.currentData() == "smtp"
        for wid in (self.smtp_host, self.smtp_port, self.smtp_user, self.smtp_from, self.secret_rows["smtp_password"], self.em_test):
            wid.setEnabled(smtp)

    def _general(self):
        w = QWidget()
        f = QFormLayout(w)
        self.message = QPlainTextEdit()
        self.message.setFixedHeight(64)
        f.addRow("Message", self.message)
        f.addRow("", self.hint("{title} is the script's title and {link} the folder link."))
        self.parent_folder = QLineEdit()
        self.parent_folder.setPlaceholderText("Empty: My Drive")
        f.addRow("Drive parent folder ID", self.parent_folder)
        self.share = QComboBox()
        self.share.addItem("Automatic: viewers by email; link sharing only for WhatsApp", "auto")
        self.share.addItem("Anyone with the link can view", "anyone_with_link")
        self.share.addItem("Private", "private")
        f.addRow("Sharing", self.share)
        self.country = QLineEdit()
        self.country.setPlaceholderText("e.g. 880")
        f.addRow("Default country code", self.country)
        f.addRow("", self.hint("Needed for numbers written with a leading 0, like 01712345678."))
        self.local_copy = QCheckBox("Save the MP3 next to the script")
        f.addRow(self.local_copy)
        save = QPushButton("Save")
        save.clicked.connect(lambda: self.save_config({
            "message_template": self.message.toPlainText().strip(), "drive_parent_folder": self.parent_folder.text().strip(),
            "share_mode": self.share.currentData(), "default_country_code": self.country.text().strip(),
            "save_local_copy": "true" if self.local_copy.isChecked() else "false",
        }))
        f.addRow("", save)
        self.about = self.hint("")
        self.about.setTextInteractionFlags(Qt.TextSelectableByMouse)
        f.addRow(self.about)
        return w

    # Data ----------------------------------------------------------------

    def load(self, c):
        self.loading = True
        try:
            self.full_access.setChecked(bool(c.get("drive_full_access")))
            self.wa_mode.setCurrentIndex(max(self.wa_mode.findData(c.get("whatsapp_mode")), 0))
            self.wa_phone_id.setText(c.get("wa_phone_number_id", ""))
            self.wa_template.setText(c.get("wa_template", ""))
            self.wa_lang.setText(c.get("wa_template_lang", ""))
            self.wa_version.setText(c.get("wa_api_version", ""))
            self.em_mode.setCurrentIndex(max(self.em_mode.findData(c.get("email_mode")), 0))
            self.smtp_host.setText(c.get("smtp_host", ""))
            self.smtp_port.setValue(int(c.get("smtp_port") or 587))
            self.smtp_user.setText(c.get("smtp_user", ""))
            self.smtp_from.setText(c.get("smtp_from", ""))
            self.message.setPlainText(c.get("message_template", ""))
            self.parent_folder.setText(c.get("drive_parent_folder", ""))
            self.share.setCurrentIndex(max(self.share.findData(c.get("share_mode")), 0))
            self.country.setText(c.get("default_country_code", ""))
            self.local_copy.setChecked(bool(c.get("save_local_copy")))
        finally:
            self.loading = False
        self._wa_mode_changed()
        self._em_mode_changed()

    def update_status(self, s):
        secrets = {x.get("name"): x.get("set") for x in s.get("secrets", [])}
        for name, row in self.secret_rows.items():
            stored = bool(secrets.get(name))
            row.edit.setPlaceholderText("Stored in the keychain" if stored else row.prompt)
            row.remove.setEnabled(stored)
        account = settings_store().get("google_account", "")
        if s.get("connected", {}).get("google"):
            self.google_state.setText("Connected as " + account if account else "Connected")
            self.connect_btn.setText("Reconnect")
            self.disconnect_btn.setEnabled(True)
        else:
            self.google_state.setText("Not connected")
            self.connect_btn.setText("Connect Google Drive")
            self.disconnect_btn.setEnabled(False)
        client = s.get("google_client")
        self.client_state.setText({"imported": "Imported", "built_in": "Built in"}.get(client, "None: import client_secret.json"))
        self.connect_btn.setEnabled(client != "none")
        backend = s.get("secrets_backend", "")
        self.about.setText("Scriptcast %s (%s) · secrets in %s · settings in %s" % (
            s.get("version", ""), s.get("commit", ""), backend, s.get("config_path", "")))

    def connect_google(self, client_json=None):
        args = ["auth", "google", "--json"]
        if client_json:
            args += ["--client-json", client_json]

        def got(res):
            a = res.result()
            if res.ok and a:
                st = settings_store()
                st["google_account"] = (a.get("email") or "").strip() or (a.get("name") or "").strip()
                save_settings_store(st)
                self.main.refresh_clients()
            self.auth_link.setText("")

        def ev(e):
            if e.get("type") == "auth_url":
                self.auth_link.setText('<a href="%s">If the browser did not open, open the Google sign-in page</a>' % e.get("url"))

        self.action(args, connected_message, refresh=True, on_result=got, on_event=ev)
        self.set_notice("Waiting for Google in the browser…")

    def disconnect_google(self):
        def got(res):
            if res.ok:
                st = settings_store()
                st.pop("google_account", None)
                save_settings_store(st)
                self.main.set_clients(None)
                for e in res.events:
                    if e.get("type") == "warning":
                        self.set_notice(e.get("message", ""), error=True)

        self.action(["auth", "google", "--logout", "--json"], "Disconnected.", refresh=True, on_result=got)

    def import_client(self):
        path, _ = QFileDialog.getOpenFileName(self, "Import client_secret.json", os.path.expanduser("~"), "JSON (*.json)")
        if path:
            self.connect_google(path)


def connected_message(res):
    """After Connect Google: "Connected as <email>", else the account's name
    (the core always sends "email", empty when Google gave none)."""
    a = res.result() or {}
    who = (a.get("email") or "").strip() or (a.get("name") or "").strip()
    return "Connected as %s." % who if who else "Connected."


def gui_state_path():
    base = os.environ.get("XDG_STATE_HOME") or os.path.join(os.path.expanduser("~"), ".local", "state")
    return os.path.join(base, "scriptcast", "gui.json")


def settings_store():
    """Small GUI-only state (the last connected Google account); no secrets."""
    try:
        with open(gui_state_path(), encoding="utf-8") as f:
            d = json.load(f)
            return d if isinstance(d, dict) else {}
    except (OSError, ValueError):
        return {}


def save_settings_store(d):
    p = gui_state_path()
    try:
        os.makedirs(os.path.dirname(p), mode=0o700, exist_ok=True)
        with open(p, "w", encoding="utf-8") as f:
            json.dump(d, f)
    except OSError:
        pass


def app_icon():
    for p in (os.path.join(HERE, "scriptcast.svg"), os.path.join(HERE, "..", "assets", "icon.svg")):
        if os.path.isfile(p):
            return QIcon(p)
    return themed_icon(["scriptcast", "audio-x-generic"])


# Screenshots (CI) -------------------------------------------------------------

DEMO_PREVIEWS = [
    {"file": "/home/editor/Scripts/Agentic AI Ep 3.txt", "title": "Agentic AI Ep 3 - Tool Calling", "has_header": True,
     "voice": "Rachel", "model": "eleven_multilingual_v2", "language": "hi", "effective_model": "eleven_multilingual_v2",
     "effective_voice": "Rachel", "whatsapp": ["+8801712345678"], "email": ["editor@example.com"], "characters": 4213,
     "requests": 1, "mp3_path": "/home/editor/Scripts/Agentic AI Ep 3 - Tool Calling.mp3", "warnings": []},
]
DEMO_CLIENTS = [
    {"name": "Acme Media", "id": "1Client0AcmeMedia", "url": "https://drive.google.com/drive/folders/1Client0AcmeMedia"},
    {"name": "Globex Studios", "id": "1Client0Globex", "url": "https://drive.google.com/drive/folders/1Client0Globex"},
]
DEMO_RESULT = {
    "file": DEMO_PREVIEWS[0]["file"], "title": DEMO_PREVIEWS[0]["title"], "ok": True, "voice": "Rachel",
    "client": "Acme Media", "client_folder_id": "1Client0AcmeMedia",
    "model": "eleven_multilingual_v2", "characters": 4213, "requests": 1,
    "mp3_path": DEMO_PREVIEWS[0]["mp3_path"], "folder_url": "https://drive.google.com/drive/folders/1AbCdEfGhIjKlMnOp",
    "sharing": [{"type": "anyone", "role": "reader"}, {"type": "user", "role": "reader", "email_address": "editor@example.com"}],
    "deliveries": [{"channel": "whatsapp", "to": "+8801712345678", "status": "opened", "detail": ""},
                   {"channel": "email", "to": "editor@example.com", "status": "sent", "detail": "Drive share invite"}],
}
DEMO_STATUS = {
    "version": "v0.1.0", "commit": "demo", "config_path": "~/.config/scriptcast/config.json", "secrets_backend": "secret-service",
    "secrets": [{"name": "elevenlabs_api_key", "set": True}, {"name": "google_token", "set": True}],
    "connected": {"elevenlabs": True, "google": True, "whatsapp_cloud_api": False, "smtp": False},
    "google_client": "built_in", "whatsapp_mode": "click_to_chat", "email_mode": "drive_invite",
}
DEMO_CONFIG = {
    "eleven_model": "eleven_multilingual_v2", "drive_full_access": False, "share_mode": "auto", "save_local_copy": True,
    "whatsapp_mode": "click_to_chat", "wa_phone_number_id": "", "wa_template": "voiceover_ready", "wa_template_lang": "en",
    "wa_api_version": "v26.0", "default_country_code": "880", "email_mode": "drive_invite", "smtp_host": "", "smtp_port": 587,
    "smtp_user": "", "smtp_from": "", "drive_parent_folder": "",
    "message_template": 'The voiceover for "{title}" is ready: {link}',
}


def screenshots(out_dir):
    """Main window (empty and after a run) and each Settings tab, with demo
    data so no core or account is needed."""
    os.makedirs(out_dir, exist_ok=True)
    win = MainWindow()
    win.resize(680, 940)
    win.show()
    QApplication.processEvents()
    saved = []

    def grab(widget, name):
        QApplication.processEvents()
        p = os.path.join(out_dir, name)
        widget.grab().save(p)
        saved.append(p)

    grab(win, "main-empty.png")
    win.status = DEMO_STATUS
    win.config = DEMO_CONFIG
    win.previews = list(DEMO_PREVIEWS)
    win.set_clients(DEMO_CLIENTS)
    win.client.setEditText("Acme Media")
    win.credits = 82000
    for name in ("Rachel", "Sarah - Mature, Reassuring, Confident", "Aria"):
        win.voice.addItem(name, name)
    win._refresh_list()
    win.job_count = 1
    for key, msg in (("parse", "4,213 characters · 1 request · 82,000 credits left"), ("tts", "Saved Agentic AI Ep 3 - Tool Calling.mp3"),
                     ("drive", DEMO_RESULT["folder_url"]), ("deliver", "1 sent · 1 opened, press Send")):
        win.steps[key].set("done", msg)
    win.results_lay.addWidget(ResultBox(DEMO_RESULT))
    grab(win, "main-result.png")
    win.open_settings(0)
    s = win.settings
    s.resize(600, 520)
    for i, name in enumerate(("accounts", "whatsapp", "email", "general")):
        s.tabs.setCurrentIndex(i)
        grab(s, "settings-%s.png" % name)
    for p in saved:
        print(p)


def main():
    if "--screenshots" in sys.argv:
        i = sys.argv.index("--screenshots")
        out = sys.argv[i + 1] if i + 1 < len(sys.argv) else "screenshots"
        app = QApplication([sys.argv[0]])
        app.setApplicationName(APP_NAME)
        screenshots(out)
        return 0
    app = QApplication(sys.argv)
    app.setApplicationName(APP_NAME)
    app.setApplicationDisplayName(APP_NAME)
    app.setDesktopFileName("scriptcast")
    app.setWindowIcon(app_icon())
    win = MainWindow()
    win.show()
    if not find_core():
        QMessageBox.critical(win, APP_NAME, "The scriptcast core was not found next to the app or on PATH. Reinstall Scriptcast.")
    win.refresh(with_clients=True)
    files = [a for a in sys.argv[1:] if not a.startswith("-") and a.lower().endswith(".txt")]
    if files:
        win.add_files(files)
    return app.exec()


if __name__ == "__main__":
    sys.exit(main())
