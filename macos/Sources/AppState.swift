import AppKit
import Foundation
import SwiftUI

/// The pipeline steps, in the order the core runs them.
enum Step: String, CaseIterable, Identifiable {
    case parse, tts, drive, deliver
    var id: String { rawValue }
    var title: String {
        switch self {
        case .parse: return "Read script"
        case .tts: return "Voiceover"
        case .drive: return "Google Drive"
        case .deliver: return "Send link"
        }
    }
}

struct StepRow: Identifiable {
    let step: Step
    var state: String = "pending" // pending, running, done, failed, skipped
    var detail: String = ""
    var progress: Double?
    var id: String { step.rawValue }
}

/// A script in the list, from `parse --json`.
struct ScriptItem: Identifiable, Hashable {
    let preview: Preview
    var id: String { preview.file }
}

/// An error the core reported, with the GUI action that fixes it.
struct RunError: Identifiable {
    let id = UUID()
    let job: Int?
    let step: String?
    let code: String?
    let message: String
}

enum SettingsTab: String, Hashable {
    case accounts, whatsapp, email, general
}

/// The fix for each error code (docs/PLAN.md, "Error codes the GUIs map to buttons").
enum Fix {
    case reconnectGoogle
    case settings(SettingsTab)

    static func forCode(_ code: String?) -> Fix? {
        switch code ?? "" {
        case "google_reauth", "google_not_connected": return .reconnectGoogle
        case "eleven_auth", "eleven_quota": return .settings(.accounts)
        case "whatsapp_auth", "whatsapp_template": return .settings(.whatsapp)
        case "smtp_auth": return .settings(.email)
        case "phone_invalid": return .settings(.general)
        default: return nil
        }
    }

    var label: String {
        switch self {
        case .reconnectGoogle: return "Reconnect Google"
        case .settings(.accounts): return "Open Accounts settings"
        case .settings(.whatsapp): return "Open WhatsApp settings"
        case .settings(.email): return "Open Email settings"
        case .settings(.general): return "Open General settings"
        }
    }
}

/// The Client field's rules, exactly as the core applies them
/// (google.NormalizeClientName and SameClient in internal/google/clients.go;
/// the Linux app has the same in check_client_name). Keep them in step.
enum ClientName: Equatable {
    case empty
    /// A name the core would refuse, with the core's reason.
    case refused(String)
    /// The normalised name: white space runs collapsed to one space, trimmed.
    case ok(String)

    static let maxLength = 100

    init(_ text: String) {
        // Swift strings are always valid Unicode, so the core's UTF-8 check
        // has nothing to catch here.
        for u in text.unicodeScalars where u != "\t" {
            if u.properties.generalCategory == .control || u == "\u{2028}" || u == "\u{2029}" {
                self = .refused("The client name contains a line break or another control character (U+\(String(format: "%04X", u.value))); type the name on one line")
                return
            }
        }
        let name = ClientName.collapse(text)
        let length = name.unicodeScalars.count
        if length == 0 {
            self = .empty
        } else if length > ClientName.maxLength {
            self = .refused("The client name is \(length) characters long; the limit is \(ClientName.maxLength)")
        } else {
            self = .ok(name)
        }
    }

    /// The name the core will use, or nil when it is empty or refused.
    var normalized: String? {
        if case .ok(let name) = self { return name }
        return nil
    }

    /// Splits on Unicode white space (Go's unicode.IsSpace, which is the
    /// White_Space property) and joins the pieces with one space.
    static func collapse(_ text: String) -> String {
        var words: [String] = []
        var word = String.UnicodeScalarView()
        for u in text.unicodeScalars {
            if u.properties.isWhitespace {
                if !word.isEmpty {
                    words.append(String(word))
                    word = String.UnicodeScalarView()
                }
            } else {
                word.append(u)
            }
        }
        if !word.isEmpty { words.append(String(word)) }
        return words.joined(separator: " ")
    }

    /// Whether two names are the same client, as the core decides: equal
    /// after collapsing white space, ignoring case. Scalars are compared, not
    /// Swift strings, because Swift's == treats é and e + U+0301 as equal and
    /// the core has no Unicode normalisation (NFC).
    static func same(_ a: String, _ b: String) -> Bool {
        key(a) == key(b)
    }

    static func key(_ name: String) -> [Unicode.Scalar] {
        collapse(name).unicodeScalars.map(fold)
    }

    /// Exact (scalar by scalar) equality, without Swift's canonical equivalence.
    static func identical(_ a: String, _ b: String) -> Bool {
        a.unicodeScalars.elementsEqual(b.unicodeScalars)
    }

    /// One scalar in Go's simple case folding (strings.EqualFold): no
    /// one-to-many mappings, so ß stays apart from SS, and dotless ı from i.
    private static func fold(_ u: Unicode.Scalar) -> Unicode.Scalar {
        if u == "\u{131}" { return u }
        if let up = single(u.properties.uppercaseMapping), let low = single(up.properties.lowercaseMapping) {
            return low
        }
        return single(u.properties.lowercaseMapping) ?? u
    }

    private static func single(_ s: String) -> Unicode.Scalar? {
        let scalars = s.unicodeScalars
        return scalars.count == 1 ? scalars.first : nil
    }
}

@MainActor
final class AppState: ObservableObject {
    // Scripts and choices.
    @Published var scripts: [ScriptItem] = []
    /// The client every script in the run is filed under. Kept while the app
    /// is open but never saved, so a new client can't inherit the last name.
    @Published var client = ""
    /// The client folders in Drive, from `clients --json`.
    @Published var clients: [ClientFolder] = []
    /// False while the list is not available (Google not connected, or the
    /// listing failed): then the caption says nothing about existence.
    @Published var clientsLoaded = false
    @Published var voices: [Voice] = []
    @Published var models: [ElevenModel] = []
    /// "" means "From file"; otherwise a voice ID.
    @Published var voiceChoice = ""
    /// "" means "From file"; otherwise a model ID.
    @Published var modelChoice = ""
    @Published var whatsapp = ""
    @Published var email = ""
    /// What the recipient fields were filled with from the headers; a run
    /// passes --whatsapp / --email only when the user changed them.
    @Published var whatsappPrefill = ""
    @Published var emailPrefill = ""
    @Published var creditsLeft: Int?

    // Run state.
    @Published var running = false
    @Published var steps: [StepRow] = Step.allCases.map { StepRow(step: $0) }
    @Published var currentJob: Int?
    @Published var jobCount = 0
    @Published var results: [RunResult] = []
    @Published var errors: [RunError] = []
    @Published var log: [String] = []
    @Published var authURL: String?
    /// Set when the core cannot run at all (missing from the app, cannot
    /// start, or killed): a banner says so, since every action would fail.
    @Published var coreProblem: String?

    // Settings.
    @Published var status: StatusData?
    @Published var config: ConfigData?
    @Published var settingsTab: SettingsTab = .accounts
    @Published var busy: String?      // a Settings action in progress
    @Published var notice: String?    // the outcome of the last Settings action
    @Published var noticeIsError = false
    @Published var noticeCode: String?
    /// The Google account last connected ("Connected as …"); not a secret.
    @Published var googleAccount: String = UserDefaults.standard.string(forKey: "googleAccount") ?? "" {
        didSet { UserDefaults.standard.set(googleAccount, forKey: "googleAccount") }
    }

    private var runCore: Core?
    private var actionCore: Core?
    /// Demo data for screenshots: no core is run.
    var demo = false
    private var terminateObserver: NSObjectProtocol?

    init() {
        // Quitting mid-run must stop the core. Nothing else would: it is a
        // separate process, so it finished the ElevenLabs request (credits
        // spent) and then died on its next output write, before uploading,
        // leaving only the local MP3.
        terminateObserver = NotificationCenter.default.addObserver(forName: NSApplication.willTerminateNotification, object: nil, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self = self else { return }
                self.stopCores()
            }
        }
    }

    /// Stops the run and any Settings action: SIGTERM, which the core turns
    /// into a clean cancel (an ElevenLabs request in flight is dropped, and
    /// nothing after it starts). The app calls this when it quits.
    func stopCores() {
        runCore?.cancel()
        actionCore?.cancel()
    }

    // MARK: Refresh

    func refreshAll() async {
        if demo { return }
        await refreshStatus()
        await refreshConfig()
        if status?.connected.elevenlabs == true {
            await refreshVoices()
        }
        if status?.connected.google == true {
            await refreshClients()
        }
    }

    /// Lists the client folders for the Client menu: on launch, after
    /// connecting Google and after each real run. A failure empties the list
    /// and adds a log line; there is no error banner.
    func refreshClients() async {
        if demo { return }
        let out = await Core().run(["clients", "--json"])
        if let d = out.result(ClientsData.self) {
            clients = d.clients
            clientsLoaded = true
        } else {
            clients = []
            clientsLoaded = false
            appendLog("Could not load the client folders: \(out.failureMessage)")
        }
    }

    // MARK: Client

    /// The client name the core will use, or nil while it is empty or refused.
    var normalizedClient: String? { ClientName(client).normalized }

    /// One menu entry per client: of folders whose names differ only in case,
    /// the first (`clients --json` lists the oldest first, the one a run uses).
    var clientSuggestions: [ClientFolder] {
        var seen = Set<[Unicode.Scalar]>()
        return clients.filter { seen.insert(ClientName.key($0.name)).inserted }
    }

    /// The line under the Client field, or nil for none.
    var clientCaption: String? {
        switch ClientName(client) {
        case .empty:
            return "The link goes to Drive folder <client> / <title>."
        case .refused(let why):
            return why
        case .ok(let name):
            guard clientsLoaded else { return nil }
            guard let match = clients.first(where: { ClientName.same($0.name, name) }) else {
                return "New client: this folder is created on the first run."
            }
            if ClientName.identical(match.name, name) {
                return "Existing client folder."
            }
            return "Uses the existing folder \"\(match.name)\"."
        }
    }

    func refreshStatus() async {
        if demo { return }
        let out = await Core().run(["status", "--json"])
        if let s = out.result(StatusData.self) {
            status = s
            coreProblem = nil
        } else {
            appendLog("Could not read the status: \(out.failureMessage)")
            coreProblem = out.unreportedFailure
            logStderr(out)
        }
    }

    func refreshConfig() async {
        if demo { return }
        let out = await Core().run(["config", "show", "--json"])
        if let c = out.result(ConfigData.self) {
            config = c
        } else {
            appendLog("Could not read the settings: \(out.failureMessage)")
        }
    }

    func refreshVoices() async {
        if demo { return }
        async let v = Core().run(["voices", "--json"])
        async let m = Core().run(["models", "--json"])
        async let q = Core().run(["quota", "--json"])
        let (vo, mo, qo) = await (v, m, q)
        if let d = vo.result(VoicesData.self) {
            voices = d.voices
        } else {
            appendLog("Could not load voices: \(vo.failureMessage)")
        }
        if let d = mo.result(ModelsData.self) {
            models = d.models
        }
        if let d = qo.result(QuotaData.self), d.available {
            creditsLeft = d.charactersLeft
        } else {
            creditsLeft = nil
        }
    }

    // MARK: Scripts

    /// Adds scripts from Open… or a drop. Not during a run: the list is the
    /// run's job list (Open… and the drop zone are disabled then too).
    func addFiles(_ urls: [URL]) async {
        guard !running else { return }
        let paths = urls.filter { $0.isFileURL }.map { $0.path }
            .filter { p in !scripts.contains { $0.preview.file == p } }
        guard !paths.isEmpty else { return }
        let out = await Core().run(["parse", "--json", "--"] + paths)
        let previews = out.results(Preview.self)
            .filter { p in !scripts.contains { $0.preview.file == p.file } }
        scripts.append(contentsOf: previews.map { ScriptItem(preview: $0) })
        for e in out.events where e.type == "error" {
            errors.append(RunError(job: nil, step: "parse", code: e.code, message: e.message ?? "Cannot read a script"))
        }
        if let why = out.unreportedFailure {
            errors.append(RunError(job: nil, step: "parse", code: nil, message: why))
            appendLog("Error: \(why)")
            logStderr(out)
        }
        prefillRecipients()
    }

    func remove(_ item: ScriptItem) {
        guard !running else { return }
        scripts.removeAll { $0.id == item.id }
        prefillRecipients()
    }

    func clearScripts() {
        guard !running else { return }
        scripts = []
        prefillRecipients()
    }

    /// Fills the recipient fields from the headers when every script agrees.
    private func prefillRecipients() {
        let wa = Set(scripts.map { $0.preview.whatsapp.joined(separator: ", ") })
        let em = Set(scripts.map { $0.preview.email.joined(separator: ", ") })
        let newWA = wa.count == 1 ? wa.first! : ""
        let newEM = em.count == 1 ? em.first! : ""
        if whatsapp == whatsappPrefill { whatsapp = newWA }
        if email == emailPrefill { email = newEM }
        whatsappPrefill = newWA
        emailPrefill = newEM
    }

    var recipientsDiffer: Bool {
        Set(scripts.map { $0.preview.whatsapp.joined(separator: ", ") + "|" + $0.preview.email.joined(separator: ", ") }).count > 1
    }

    var estimate: String {
        let chars = scripts.reduce(0) { $0 + $1.preview.characters }
        let reqs = scripts.reduce(0) { $0 + $1.preview.requests }
        var s = "\(chars.formatted()) characters · \(reqs) request\(reqs == 1 ? "" : "s")"
        if let c = creditsLeft {
            s += " · \(c.formatted()) credits left"
        }
        return s
    }

    // MARK: Run

    func run(dryRun: Bool = false) {
        guard !running, !scripts.isEmpty, let clientName = normalizedClient else { return }
        running = true
        steps = Step.allCases.map { StepRow(step: $0) }
        results = []
        errors = []
        currentJob = nil
        jobCount = scripts.count
        authURL = nil
        var args = ["run", "--json"]
        if dryRun { args.append("--dry-run") }
        if !voiceChoice.isEmpty { args += ["--voice", voiceChoice] }
        if !modelChoice.isEmpty { args += ["--model", modelChoice] }
        if whatsapp != whatsappPrefill { args.append("--whatsapp=" + whatsapp) }
        if email != emailPrefill { args.append("--email=" + email) }
        args.append("--client=" + clientName)
        args.append("--")
        args += scripts.map { $0.preview.file }
        appendLog("Running \(scripts.count) script\(scripts.count == 1 ? "" : "s")")

        let core = Core()
        runCore = core
        Task {
            // Results are shown as each script finishes (handleRunEvent), so
            // the first link can be copied while the rest of a batch runs.
            let out = await core.run(args) { [weak self] ev, line in self?.handleRunEvent(ev, line: line) }
            if let why = out.unreportedFailure {
                // The core is missing, could not start, was killed or
                // crashed: it reported nothing, so say so here.
                for i in self.steps.indices where self.steps[i].state == "running" {
                    self.steps[i].state = "failed"
                }
                self.errors.append(RunError(job: nil, step: nil, code: nil, message: why))
                self.appendLog("Error: \(why)")
                self.logStderr(out)
            } else if !out.ok, self.errors.isEmpty {
                self.errors.append(RunError(job: nil, step: nil, code: out.error?.code, message: out.failureMessage))
            }
            self.running = false
            self.runCore = nil
            if !dryRun {
                await self.refreshVoices()
                await self.refreshClients() // a new client folder may exist now
            }
        }
    }

    func cancel() {
        runCore?.cancel()
        appendLog("Cancelling…")
    }

    private func handleRunEvent(_ ev: CoreEvent, line: Data) {
        switch ev.type {
        case "step":
            guard let name = ev.step, let step = Step(rawValue: name) else { return }
            if let j = ev.job, j != currentJob {
                currentJob = j
                steps = Step.allCases.map { StepRow(step: $0) }
            }
            if let i = steps.firstIndex(where: { $0.step == step }) {
                steps[i].state = ev.state ?? steps[i].state
                if let m = ev.message, !m.isEmpty { steps[i].detail = m }
                steps[i].progress = ev.progress
            }
        case "error":
            errors.append(RunError(job: ev.job, step: ev.step, code: ev.code, message: ev.message ?? "Failed"))
            appendLog("Error: \(ev.message ?? "")", job: ev.job)
        case "warning":
            appendLog("Warning: \(ev.message ?? "")", job: ev.job)
        case "log":
            appendLog(ev.message ?? "", job: ev.job)
        case "result":
            if let r = Core.result(RunResult.self, from: line) {
                results.append(r)
            }
        case "auth_url":
            authURL = ev.url
        default:
            break
        }
    }

    /// Puts what the core wrote on stderr into the log (a crash's trace).
    private func logStderr(_ out: CoreOutput) {
        let lines = out.stderr.split(separator: "\n", omittingEmptySubsequences: true)
        for line in lines.prefix(40) {
            appendLog("core: \(line)")
        }
        if lines.count > 40 {
            appendLog("core: … \(lines.count - 40) more lines")
        }
    }

    func appendLog(_ line: String, job: Int? = nil) {
        if let j = job, jobCount > 1 {
            log.append("[script \(j + 1)] \(line)")
        } else {
            log.append(line)
        }
        if log.count > 2000 { log.removeFirst(log.count - 2000) }
    }

    func title(ofJob j: Int?) -> String {
        guard let j = j, j < scripts.count else { return "" }
        return scripts[j].preview.title
    }

    // MARK: Settings actions

    private func begin(_ what: String) -> Core {
        busy = what
        notice = nil
        noticeCode = nil
        noticeIsError = false
        let c = Core()
        actionCore = c
        return c
    }

    private func finish(_ out: CoreOutput, success: String) {
        busy = nil
        actionCore = nil
        if out.ok {
            notice = success
            noticeIsError = false
        } else {
            notice = out.failureMessage
            noticeIsError = true
            noticeCode = out.error?.code
        }
    }

    func cancelAction() {
        actionCore?.cancel()
    }

    /// Saves a secret through the core's stdin.
    func saveSecret(_ name: String, _ value: String) async {
        let v = value.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !v.isEmpty else { return }
        let out = await begin("Saving…").run(["secret", "set", name], stdin: v)
        finish(out, success: "Saved.")
        await refreshStatus()
        if name == "elevenlabs_api_key", out.ok { await refreshVoices() }
    }

    func deleteSecret(_ name: String) async {
        let out = await begin("Removing…").run(["secret", "delete", name])
        finish(out, success: "Removed.")
        await refreshStatus()
    }

    /// Saves settings; values may be empty to restore the default.
    func setConfig(_ pairs: [String: String]) async {
        guard !pairs.isEmpty else { return }
        let args = ["config", "set"] + pairs.sorted { $0.key < $1.key }.map { "\($0.key)=\($0.value)" }
        let out = await begin("Saving…").run(args)
        finish(out, success: "Saved.")
        await refreshConfig()
        await refreshStatus()
    }

    func testElevenLabs() async {
        let out = await begin("Testing…").run(["voices", "--json"])
        let n = out.result(VoicesData.self)?.voices.count ?? 0
        finish(out, success: "The key works: \(n) voices.")
        if out.ok { await refreshVoices() }
    }

    func connectGoogle(clientJSON: URL? = nil) async {
        var args = ["auth", "google", "--json"]
        if let u = clientJSON { args += ["--client-json", u.path] }
        let core = begin("Waiting for Google in the browser…")
        let out = await core.run(args) { [weak self] ev, _ in
            if ev.type == "auth_url" { self?.authURL = ev.url }
        }
        if let a = out.result(AuthData.self) {
            // The core always sends "email", empty when Google gave none.
            googleAccount = [a.email, a.name].compactMap { $0 }
                .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
                .first { !$0.isEmpty } ?? ""
        }
        finish(out, success: googleAccount.isEmpty ? "Connected." : "Connected as \(googleAccount).")
        authURL = nil
        await refreshStatus()
        await refreshConfig()
        if out.ok { await refreshClients() }
    }

    func disconnectGoogle() async {
        let out = await begin("Disconnecting…").run(["auth", "google", "--logout", "--json"])
        var msg = "Disconnected."
        for e in out.events where e.type == "warning" { msg = e.message ?? msg }
        finish(out, success: msg)
        if out.ok {
            googleAccount = ""
            clients = []
            clientsLoaded = false
        }
        await refreshStatus()
    }

    func testWhatsApp(_ number: String) async {
        let out = await begin("Sending…").run(["test", "whatsapp", number, "--json"])
        let d = out.result(Delivery.self)
        let success = d?.status == "opened" ? "WhatsApp is open with a test message: press Send." : "WhatsApp accepted the test message. Check the phone."
        finish(out, success: success)
    }

    func testEmail(_ address: String) async {
        let out = await begin("Sending…").run(["test", "email", address, "--json"])
        finish(out, success: "Sent a test email to \(address).")
    }

    // MARK: Results

    func open(_ urlString: String?) {
        guard let s = urlString, let u = URL(string: s) else { return }
        NSWorkspace.shared.open(u)
    }

    func copy(_ s: String?) {
        guard let s = s else { return }
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(s, forType: .string)
    }

    func showInFinder(_ path: String?) {
        guard let p = path, !p.isEmpty else { return }
        NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: p)])
    }
}
