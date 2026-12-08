import AppKit
import SwiftUI

/// `Scriptcast --screenshots DIR` draws the main window and each Settings
/// tab with demo data into PNG files, then quits. CI uses it to check the
/// layout without a screen or any account; nothing runs the core.
@MainActor
enum Snapshots {
    nonisolated static func requestedDirectory() -> String? {
        let args = CommandLine.arguments
        guard let i = args.firstIndex(of: "--screenshots") else { return nil }
        return i + 1 < args.count ? args[i + 1] : "screenshots"
    }

    static func run(into dir: String) {
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        let state = demoState()
        save(MainView().environmentObject(state), size: CGSize(width: 640, height: 1080), to: dir + "/main-result.png")
        let empty = AppState()
        empty.demo = true
        save(MainView().environmentObject(empty), size: CGSize(width: 640, height: 720), to: dir + "/main-empty.png")
        for tab in [SettingsTab.accounts, .whatsapp, .email, .general] {
            state.settingsTab = tab
            save(SettingsView().environmentObject(state), size: CGSize(width: 560, height: 560), to: dir + "/settings-\(tab.rawValue).png")
        }
    }

    private static func save<V: View>(_ view: V, size: CGSize, to path: String) {
        let host = NSHostingView(rootView: view)
        host.frame = NSRect(origin: .zero, size: size)
        let window = NSWindow(contentRect: host.frame, styleMask: [.titled], backing: .buffered, defer: false)
        window.contentView = host
        window.layoutIfNeeded()
        RunLoop.main.run(until: Date().addingTimeInterval(0.6))
        host.layoutSubtreeIfNeeded()
        guard let rep = host.bitmapImageRepForCachingDisplay(in: host.bounds) else { return }
        host.cacheDisplay(in: host.bounds, to: rep)
        if let data = rep.representation(using: .png, properties: [:]) {
            try? data.write(to: URL(fileURLWithPath: path))
            print(path)
        }
    }

    static func demoState() -> AppState {
        let s = AppState()
        s.demo = true
        let preview = Preview(
            file: "/Users/editor/Scripts/Agentic AI Ep 3.txt", title: "Agentic AI Ep 3 - Tool Calling", hasHeader: true,
            voice: "Rachel", model: "eleven_multilingual_v2", language: "hi", effectiveModel: "eleven_multilingual_v2",
            effectiveVoice: "Rachel", whatsapp: ["+8801712345678"], email: ["editor@example.com"], characters: 4213,
            requests: 1, mp3Path: "/Users/editor/Scripts/Agentic AI Ep 3 - Tool Calling.mp3", warnings: [])
        s.scripts = [ScriptItem(preview: preview)]
        s.client = "Acme Media"
        s.clients = [
            ClientFolder(name: "Acme Media", id: "1Client0AcmeMedia", url: "https://drive.google.com/drive/folders/1Client0AcmeMedia"),
            ClientFolder(name: "Globex Studios", id: "1Client0Globex", url: "https://drive.google.com/drive/folders/1Client0Globex"),
        ]
        s.clientsLoaded = true
        s.voices = [Voice(voiceId: "voice000000000000001", name: "Rachel", category: "premade"),
                    Voice(voiceId: "voice000000000000002", name: "Aria", category: "premade")]
        s.models = [ElevenModel(modelId: "eleven_multilingual_v2", name: "Eleven Multilingual v2", maxCharacters: 10000)]
        s.whatsapp = "+8801712345678"
        s.whatsappPrefill = s.whatsapp
        s.email = "editor@example.com"
        s.emailPrefill = s.email
        s.creditsLeft = 82000
        s.jobCount = 1
        s.steps = [
            StepRow(step: .parse, state: "done", detail: "4,213 characters · 1 request · 82,000 credits left"),
            StepRow(step: .tts, state: "done", detail: "Saved Agentic AI Ep 3 - Tool Calling.mp3"),
            StepRow(step: .drive, state: "done", detail: "https://drive.google.com/drive/folders/1AbCdEfGhIjKlMnOp"),
            StepRow(step: .deliver, state: "done", detail: "1 sent · 1 opened, press Send"),
        ]
        s.results = [RunResult(
            file: preview.file, title: preview.title, ok: true, dryRun: false, voice: "Rachel", model: "eleven_multilingual_v2",
            characters: 4213, requests: 1, creditsLeft: 82000, mp3Path: preview.mp3Path, folderId: "1AbCdEfGhIjKlMnOp",
            folderUrl: "https://drive.google.com/drive/folders/1AbCdEfGhIjKlMnOp",
            client: "Acme Media", clientFolderId: "1Client0AcmeMedia",
            sharing: [Grant(type: "anyone", role: "reader", emailAddress: nil, error: nil),
                      Grant(type: "user", role: "reader", emailAddress: "editor@example.com", error: nil)],
            deliveries: [Delivery(channel: "whatsapp", to: "+8801712345678", status: "opened", detail: nil),
                         Delivery(channel: "email", to: "editor@example.com", status: "sent", detail: "Drive share invite")])]
        s.status = StatusData(
            version: "v0.1.0", commit: "demo", configPath: "~/Library/Application Support/Scriptcast/config.json",
            secretsBackend: "keychain", secretsWarning: nil, secretsDetail: nil,
            secrets: [SecretStatus(name: "elevenlabs_api_key", set: true, source: "keychain"),
                      SecretStatus(name: "google_token", set: true, source: "keychain")],
            connected: Connected(elevenlabs: true, google: true, whatsappCloudApi: false, smtp: false),
            googleClient: "built_in", whatsappMode: "click_to_chat", emailMode: "drive_invite")
        s.config = ConfigData(
            elevenModel: "eleven_multilingual_v2", elevenVoice: "", elevenOutputFormat: "mp3_44100_128", googleClientId: "",
            driveParentFolder: "", driveFullAccess: false, shareMode: "auto", saveLocalCopy: true, whatsappMode: "click_to_chat",
            waPhoneNumberId: "", waTemplate: "voiceover_ready", waTemplateLang: "en", waApiVersion: "v26.0",
            defaultCountryCode: "880", emailMode: "drive_invite", smtpHost: "", smtpPort: 587, smtpUser: "", smtpFrom: "",
            messageTemplate: "The voiceover for \"{title}\" is ready: {link}")
        s.googleAccount = "editor@example.com"
        return s
    }
}

/// `Scriptcast --selftest FILE` runs the bundled core's offline commands
/// (status, config show, parse, run --dry-run) and checks that every answer
/// decodes into the Swift types, then quits with 0 or 1. CI uses it to catch
/// a mismatch between the core's JSON and the app.
@MainActor
enum SelfTest {
    nonisolated static func requestedFile() -> String? {
        let args = CommandLine.arguments
        guard let i = args.firstIndex(of: "--selftest"), i + 1 < args.count else { return nil }
        return args[i + 1]
    }

    static func run(file: String) async -> Int32 {
        // One line at a time, so CI's log keeps every check even if the
        // app is killed before it exits.
        setvbuf(stdout, nil, _IOLBF, 0)
        var failures: [String] = []
        func check(_ ok: Bool, _ what: String) {
            print((ok ? "ok   " : "FAIL ") + what)
            if !ok { failures.append(what) }
        }
        guard Core.executableURL() != nil else {
            print("FAIL the core is not in the app bundle")
            return 1
        }
        let status = await Core().run(["status", "--json"])
        check(status.result(StatusData.self) != nil, "status --json decodes (exit \(status.exitCode))")
        let config = await Core().run(["config", "show", "--json"])
        check(config.result(ConfigData.self) != nil, "config show --json decodes (exit \(config.exitCode))")
        let parse = await Core().run(["parse", "--json", "--", file])
        let previews = parse.results(Preview.self)
        check(previews.count == 1 && !(previews.first?.title.isEmpty ?? true), "parse --json decodes: \(previews.first?.title ?? "nothing")")
        let run = await Core().run(["run", "--json", "--dry-run", "--client=Self Test", "--", file])
        let results = run.results(RunResult.self)
        check(results.count == 1 && results.first?.dryRun == true, "run --dry-run decodes (exit \(run.exitCode))")
        check(run.events.contains { $0.type == "step" && $0.step == "tts" && $0.state == "skipped" }, "run --dry-run step events")
        check(results.first?.client == "Self Test", "run --dry-run result names the client: \(results.first?.client ?? "none")")
        let clients = await Core().run(["clients", "--json"])
        check(clients.exitCode == 2 && clients.error?.code == "google_not_connected",
              "clients without Google gives google_not_connected (exit \(clients.exitCode), \(clients.error?.code ?? "no code"))")
        let quota = await Core().run(["quota", "--json"])
        check(quota.exitCode == 2 && quota.error?.code == "eleven_auth", "quota without a key gives eleven_auth")

        // The Client field's rules (ClientName) agree with the core's.
        let hundred = String(repeating: "\u{995}", count: 99) + "x"
        let names: [(String, String)] = [
            ("spaces and a tab", "  acme \t  Media "),
            ("no-break and ideographic spaces", "Acme\u{a0}\u{3000}Media"),
            ("a zero-width space", "Acme\u{200b}Media"),
            ("only a tab", "\t"),
            ("a newline", "Acme\nMedia"),
            ("U+0085", "Acme\u{85}Media"),
            ("U+2028", "Acme\u{2028}Media"),
            ("100 characters", hundred),
            ("101 characters", hundred + "y"),
        ]
        for (label, name) in names {
            let out = await Core().run(["run", "--json", "--dry-run", "--client=" + name, "--", file])
            let refused = out.exitCode == 2 && out.error?.code == "client_invalid"
            let core: String? = refused ? nil : (out.results(RunResult.self).first?.client ?? "exit \(out.exitCode)")
            let app = ClientName(name).normalized
            check(core == app, "client name rule, \(label): core \(core ?? "refuses"), app \(app ?? "refuses")")
        }
        check(ClientName.same("Acme Media", "  ACME \t media "), "same client ignoring case and spaces")
        check(ClientName.same("\u{3a9}mega", "\u{3c9}MEGA"), "same client: Greek case")
        check(!ClientName.same("Stra\u{df}e", "STRASSE"), "simple case folding only, as the core")
        check(!ClientName.same("\u{e9}", "e\u{301}"), "no Unicode normalisation, as the core")
        check(ClientName("   ") == .empty && ClientName("") == .empty, "an empty client name")
        return failures.isEmpty ? 0 : 1
    }
}
