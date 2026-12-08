import SwiftUI
import UniformTypeIdentifiers

struct MainView: View {
    @EnvironmentObject var state: AppState
    @Environment(\.openSettings) private var openSettings
    @State private var showImporter = false
    @State private var dropTargeted = false
    @State private var showLog = false

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                if let problem = state.coreProblem {
                    Banner(text: problem)
                }
                if let w = state.status?.secretsWarning, !w.isEmpty {
                    Banner(text: w + ". " + (state.status?.secretsDetail ?? ""))
                }
                if let missing = setupMissing {
                    HStack {
                        Image(systemName: "person.crop.circle.badge.exclamationmark").foregroundStyle(.blue)
                        Text("To start, \(missing) in Settings → Accounts.")
                        Spacer()
                        Button("Open Settings") {
                            state.settingsTab = .accounts
                            openSettings()
                        }
                    }
                    .padding(10)
                    .background(RoundedRectangle(cornerRadius: 8).fill(Color.blue.opacity(0.10)))
                }
                scriptsSection
                clientSection
                choicesSection
                recipientsSection
                runSection
                stepsSection
                if !state.errors.isEmpty { errorsSection }
                if !state.results.isEmpty { resultsSection }
                logSection
            }
            .padding(20)
            .frame(maxWidth: 760, alignment: .leading)
        }
        .frame(minWidth: 560, minHeight: 620)
        .fileImporter(isPresented: $showImporter, allowedContentTypes: [.plainText], allowsMultipleSelection: true) { result in
            if case let .success(urls) = result {
                Task { await state.addFiles(urls) }
            }
        }
        .task { await state.refreshAll() }
    }

    // 1. Scripts: drop zone and Open…
    private var scriptsSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text("Scripts").font(.headline)
                Spacer()
                // The list is the run's job list: it can't change mid-run.
                Button("Open…") { showImporter = true }
                    .keyboardShortcut("o")
                    .disabled(state.running)
                if !state.scripts.isEmpty {
                    Button("Clear") { state.clearScripts() }
                        .disabled(state.running)
                }
                SettingsLink {
                    Label("Settings", systemImage: "gearshape")
                }
                .help("Accounts, WhatsApp, Email and General settings (⌘,)")
            }
            if state.scripts.isEmpty {
                RoundedRectangle(cornerRadius: 10)
                    .strokeBorder(style: StrokeStyle(lineWidth: 1.5, dash: [6]))
                    .foregroundStyle(dropTargeted ? Color.accentColor : Color.secondary.opacity(0.5))
                    .frame(height: 90)
                    .overlay(Text("Drop .txt scripts here, or choose Open…").foregroundStyle(.secondary))
            } else {
                VStack(spacing: 0) {
                    ForEach(state.scripts) { item in
                        ScriptRow(item: item) { state.remove(item) }
                            .disabled(state.running)
                        Divider()
                    }
                }
                .background(RoundedRectangle(cornerRadius: 8).fill(Color(nsColor: .controlBackgroundColor)))
            }
        }
        .dropDestination(for: URL.self) { urls, _ in
            guard !state.running else { return false }
            let txt = urls.filter { $0.pathExtension.lowercased() == "txt" }
            Task { await state.addFiles(txt) }
            return !txt.isEmpty
        } isTargeted: { dropTargeted = $0 && !state.running }
    }

    // Client: every script in the run is filed under this client's folder.
    private var clientSection: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("Client").font(.headline)
            HStack(spacing: 6) {
                TextField("Client", text: $state.client, prompt: Text("Client name, e.g. Acme Media"))
                    .textFieldStyle(.roundedBorder)
                    .labelsHidden()
                Menu {
                    ForEach(state.clientSuggestions) { c in
                        Button(c.name) { state.client = c.name }
                    }
                } label: {
                    Label("Client folders", systemImage: "chevron.down")
                        .labelStyle(.iconOnly)
                }
                .menuStyle(.button)
                .buttonStyle(.borderless)
                .menuIndicator(.hidden)
                .fixedSize()
                .disabled(state.clientSuggestions.isEmpty)
                .help("Client folders already in Drive")
            }
            if let caption = state.clientCaption {
                Text(caption).font(.caption).foregroundStyle(.secondary)
            }
        }
        .disabled(state.running)
    }

    // 2. Voice and model pickers.
    private var choicesSection: some View {
        HStack(spacing: 16) {
            Picker("Voice", selection: $state.voiceChoice) {
                Text("From file").tag("")
                if !state.voices.isEmpty { Divider() }
                ForEach(state.voices) { v in
                    Text(v.name).tag(v.voiceId)
                }
            }
            Picker("Model", selection: $state.modelChoice) {
                Text("From file").tag("")
                if !state.models.isEmpty { Divider() }
                ForEach(state.models) { m in
                    Text(m.name).tag(m.modelId)
                }
            }
        }
        .disabled(state.running)
    }

    // 3. Recipients, prefilled from the headers.
    private var recipientsSection: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("Send the folder link to").font(.headline)
            LabeledContent("WhatsApp") {
                TextField(state.recipientsDiffer ? "From each script" : "+8801712345678, …", text: $state.whatsapp)
                    .textFieldStyle(.roundedBorder)
            }
            LabeledContent("Email") {
                TextField(state.recipientsDiffer ? "From each script" : "editor@example.com, …", text: $state.email)
                    .textFieldStyle(.roundedBorder)
            }
        }
        .disabled(state.running)
    }

    // 4 and 5. Estimate, Run and Cancel.
    private var runSection: some View {
        HStack {
            if !state.scripts.isEmpty {
                Text(state.estimate).foregroundStyle(.secondary)
            }
            Spacer()
            if state.running {
                Button("Cancel", role: .cancel) { state.cancel() }
                    .keyboardShortcut(.cancelAction)
            } else {
                Button("Check") { state.run(dryRun: true) }
                    .disabled(state.scripts.isEmpty || state.normalizedClient == nil)
                    .help(checkHelp)
                Button("Run") { state.run() }
                    .keyboardShortcut(.defaultAction)
                    .disabled(state.scripts.isEmpty || state.normalizedClient == nil)
                    .help(runHelp)
            }
        }
    }

    private var checkHelp: String {
        state.normalizedClient == nil ? "Type the client name" : "Check the scripts, voice and connections without spending credits"
    }

    private var runHelp: String {
        state.normalizedClient == nil ? "Type the client name" : "Make the voiceovers, file them in Drive and send the links"
    }

    // 6. Four step rows.
    private var stepsSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            if let j = state.currentJob, state.jobCount > 1 {
                Text("Script \(j + 1) of \(state.jobCount): \(state.title(ofJob: j))")
                    .font(.subheadline).foregroundStyle(.secondary)
            }
            ForEach(state.steps) { row in
                StepRowView(row: row)
            }
            if let u = state.authURL {
                Link("Open the Google sign-in page", destination: URL(string: u) ?? URL(string: "https://accounts.google.com")!)
            }
        }
    }

    private var errorsSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            ForEach(state.errors) { e in
                HStack(alignment: .top) {
                    Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.red)
                    VStack(alignment: .leading, spacing: 4) {
                        if let j = e.job, state.jobCount > 1 {
                            Text("Script \(j + 1): \(state.title(ofJob: j))").font(.caption).foregroundStyle(.secondary)
                        }
                        Text(e.message).textSelection(.enabled)
                        if let fix = Fix.forCode(e.code) {
                            Button(fix.label) { apply(fix) }
                        }
                    }
                }
            }
        }
        .padding(12)
        .background(RoundedRectangle(cornerRadius: 8).fill(Color.red.opacity(0.08)))
    }

    // 7. Results: folder link, Copy link, Open in browser, Show MP3 in Finder.
    private var resultsSection: some View {
        VStack(alignment: .leading, spacing: 12) {
            ForEach(Array(state.results.enumerated()), id: \.offset) { _, r in
                ResultView(result: r)
            }
        }
    }

    private var logSection: some View {
        DisclosureGroup("Log", isExpanded: $showLog) {
            ScrollView {
                Text(state.log.joined(separator: "\n"))
                    .font(.system(.caption, design: .monospaced))
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .frame(height: 160)
        }
    }

    /// What still needs connecting, or nil when the accounts are ready.
    private var setupMissing: String? {
        guard let c = state.status?.connected else { return nil }
        var parts: [String] = []
        if !c.elevenlabs { parts.append("add your ElevenLabs API key") }
        if !c.google { parts.append("connect Google Drive") }
        return parts.isEmpty ? nil : parts.joined(separator: " and ")
    }

    private func apply(_ fix: Fix) {
        switch fix {
        case .reconnectGoogle:
            state.settingsTab = .accounts
            Task { await state.connectGoogle() }
        case .settings(let tab):
            state.settingsTab = tab
            openSettings()
        }
    }
}

struct Banner: View {
    let text: String
    var body: some View {
        HStack(alignment: .top) {
            Image(systemName: "exclamationmark.shield").foregroundStyle(.orange)
            Text(text).font(.callout)
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 8).fill(Color.orange.opacity(0.12)))
    }
}

struct ScriptRow: View {
    let item: ScriptItem
    let remove: () -> Void
    var body: some View {
        let p = item.preview
        HStack(alignment: .top) {
            VStack(alignment: .leading, spacing: 2) {
                Text(p.title).font(.body.weight(.medium))
                Text(detail(p)).font(.caption).foregroundStyle(.secondary)
                ForEach(p.warnings, id: \.self) { w in
                    Label(w, systemImage: "exclamationmark.triangle").font(.caption).foregroundStyle(.orange)
                }
            }
            Spacer()
            Button(action: remove) { Image(systemName: "xmark.circle.fill") }
                .buttonStyle(.borderless)
                .foregroundStyle(.secondary)
                .help("Remove from the list")
        }
        .padding(.vertical, 6)
        .padding(.horizontal, 10)
    }

    private func detail(_ p: Preview) -> String {
        var parts = ["\(p.characters.formatted()) characters"]
        parts.append(p.effectiveVoice.isEmpty ? "no voice set" : "voice \(p.effectiveVoice)")
        let rcpt = p.whatsapp + p.email
        if !rcpt.isEmpty { parts.append("to " + rcpt.joined(separator: ", ")) }
        return parts.joined(separator: " · ")
    }
}

struct StepRowView: View {
    let row: StepRow
    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            icon.frame(width: 18)
            VStack(alignment: .leading, spacing: 2) {
                Text(row.step.title)
                if !row.detail.isEmpty {
                    Text(row.detail).font(.caption).foregroundStyle(.secondary).lineLimit(2)
                }
                if row.state == "running", let p = row.progress, p > 0 {
                    ProgressView(value: p).frame(maxWidth: 260)
                }
            }
        }
    }

    @ViewBuilder private var icon: some View {
        switch row.state {
        case "running":
            ProgressView().controlSize(.small)
        case "done":
            Image(systemName: "checkmark.circle.fill").foregroundStyle(.green)
        case "failed":
            Image(systemName: "xmark.octagon.fill").foregroundStyle(.red)
        case "skipped":
            Image(systemName: "minus.circle").foregroundStyle(.secondary)
        default:
            Image(systemName: "circle").foregroundStyle(.secondary)
        }
    }
}

struct ResultView: View {
    @EnvironmentObject var state: AppState
    let result: RunResult

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Image(systemName: result.ok ? "checkmark.seal.fill" : "exclamationmark.triangle.fill")
                    .foregroundStyle(result.ok ? Color.green : Color.orange)
                Text(heading).font(.headline)
                if result.dryRun == true { Text("check only").font(.caption).foregroundStyle(.secondary) }
            }
            if let url = result.folderUrl {
                Text(url).font(.callout).textSelection(.enabled)
                HStack {
                    Button("Copy link") { state.copy(url) }
                    Button("Open in browser") { state.open(url) }
                    if let mp3 = result.mp3Path, !mp3.isEmpty {
                        Button("Show MP3 in Finder") { state.showInFinder(mp3) }
                    }
                }
            }
            if let sharing = result.sharing, !sharing.isEmpty {
                Text("Shared: " + sharing.map(describe).joined(separator: "; "))
                    .font(.caption).foregroundStyle(.secondary)
            }
            ForEach(result.deliveries, id: \.self) { d in
                Label(deliveryText(d), systemImage: deliveryIcon(d))
                    .font(.callout)
                    .foregroundStyle(d.status == "failed" ? Color.red : Color.primary)
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 8).fill(Color(nsColor: .controlBackgroundColor)))
    }

    /// "<client> / <title>", the folder the link opens.
    private var heading: String {
        if let c = result.client, !c.isEmpty { return "\(c) / \(result.title)" }
        return result.title
    }

    private func describe(_ g: Grant) -> String {
        let who = g.type == "anyone" ? "anyone with the link" : (g.emailAddress ?? "")
        if let e = g.error, !e.isEmpty { return "\(who) (failed)" }
        return "\(who) can view"
    }

    private func deliveryText(_ d: Delivery) -> String {
        let channel = d.channel == "whatsapp" ? "WhatsApp" : "Email"
        switch d.status {
        case "sent": return "\(channel) \(d.to): sent"
        case "opened": return "\(channel) \(d.to): opened, press Send"
        default: return "\(channel) \(d.to): \(d.status) · \(d.detail ?? "")"
        }
    }

    private func deliveryIcon(_ d: Delivery) -> String {
        switch d.status {
        case "sent": return "paperplane.fill"
        case "opened": return "hand.tap"
        case "failed": return "xmark.octagon"
        default: return "link"
        }
    }
}
