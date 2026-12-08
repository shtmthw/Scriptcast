import SwiftUI
import UniformTypeIdentifiers

/// Settings (⌘,): Accounts, WhatsApp, Email, General. Secrets go to the
/// core on stdin and are never shown again; the fields only say whether
/// one is stored.
struct SettingsView: View {
    @EnvironmentObject var state: AppState

    var body: some View {
        TabView(selection: $state.settingsTab) {
            AccountsTab().tabItem { Label("Accounts", systemImage: "person.crop.circle") }.tag(SettingsTab.accounts)
            WhatsAppTab().tabItem { Label("WhatsApp", systemImage: "message") }.tag(SettingsTab.whatsapp)
            EmailTab().tabItem { Label("Email", systemImage: "envelope") }.tag(SettingsTab.email)
            GeneralTab().tabItem { Label("General", systemImage: "gearshape") }.tag(SettingsTab.general)
        }
        .frame(width: 560)
        .padding(.vertical, 8)
        .task {
            await state.refreshStatus()
            await state.refreshConfig()
        }
    }
}

/// The outcome of the last action, with a progress spinner while it runs.
struct ActionStatus: View {
    @EnvironmentObject var state: AppState
    var body: some View {
        if let b = state.busy {
            HStack {
                ProgressView().controlSize(.small)
                Text(b).foregroundStyle(.secondary)
                Button("Cancel") { state.cancelAction() }
            }
        } else if let n = state.notice {
            Label(n, systemImage: state.noticeIsError ? "xmark.octagon.fill" : "checkmark.circle.fill")
                .foregroundStyle(state.noticeIsError ? Color.red : Color.green)
                .textSelection(.enabled)
        }
    }
}

@MainActor private func isSet(_ state: AppState, _ name: String) -> Bool {
    state.status?.secrets.first { $0.name == name }?.set ?? false
}

struct SecretField: View {
    @EnvironmentObject var state: AppState
    let title: String
    let name: String
    let prompt: String
    @State private var value = ""

    var body: some View {
        LabeledContent(title) {
            HStack {
                SecureField(isSet(state, name) ? "Stored in the keychain" : prompt, text: $value)
                    .textFieldStyle(.roundedBorder)
                Button("Save") {
                    let v = value
                    value = ""
                    Task { await state.saveSecret(name, v) }
                }
                .disabled(value.trimmingCharacters(in: .whitespaces).isEmpty || state.busy != nil)
                if isSet(state, name) {
                    Button("Remove") { Task { await state.deleteSecret(name) } }
                        .disabled(state.busy != nil)
                }
            }
        }
    }
}

struct AccountsTab: View {
    @EnvironmentObject var state: AppState
    @State private var showClientImporter = false

    var body: some View {
        Form {
            Section("ElevenLabs") {
                SecretField(title: "API key", name: "elevenlabs_api_key", prompt: "Paste the API key")
                HStack {
                    Text("Use a restricted key: text-to-speech, voices read, user read.")
                        .font(.caption).foregroundStyle(.secondary)
                    Spacer()
                    Button("Test") { Task { await state.testElevenLabs() } }
                        .disabled(!isSet(state, "elevenlabs_api_key") || state.busy != nil)
                }
            }
            Section("Google Drive") {
                if state.status?.connected.google == true {
                    LabeledContent("Status", value: state.googleAccount.isEmpty ? "Connected" : "Connected as \(state.googleAccount)")
                    HStack {
                        Button("Reconnect") { Task { await state.connectGoogle() } }
                        Button("Disconnect") { Task { await state.disconnectGoogle() } }
                    }
                    .disabled(state.busy != nil)
                } else {
                    LabeledContent("Status", value: "Not connected")
                    Button("Connect Google Drive") { Task { await state.connectGoogle() } }
                        .disabled(state.busy != nil || state.status?.googleClient == "none")
                }
                LabeledContent("OAuth client", value: clientText)
                Button("Import client_secret.json…") { showClientImporter = true }
                    .disabled(state.busy != nil)
                Toggle("Full Drive access", isOn: Binding(
                    get: { state.config?.driveFullAccess ?? false },
                    set: { on in Task { await state.setConfig(["drive_full_access": on ? "true" : "false"]) } }
                ))
                Text("Off: Scriptcast sees only the folders and files it creates. On needs reconnecting, and Google verification for public use.")
                    .font(.caption).foregroundStyle(.secondary)
                if let u = state.authURL, let url = URL(string: u) {
                    Link("If the browser did not open, open the Google sign-in page", destination: url)
                }
            }
            ActionStatus()
        }
        .formStyle(.grouped)
        .fileImporter(isPresented: $showClientImporter, allowedContentTypes: [.json]) { result in
            if case let .success(url) = result {
                Task { await state.connectGoogle(clientJSON: url) }
            }
        }
    }

    private var clientText: String {
        switch state.status?.googleClient {
        case "imported": return "Imported"
        case "built_in": return "Built in"
        default: return "None: import client_secret.json"
        }
    }
}

struct WhatsAppTab: View {
    @EnvironmentObject var state: AppState
    @State private var mode = "click_to_chat"
    @State private var phoneID = ""
    @State private var template = ""
    @State private var lang = ""
    @State private var version = ""
    @State private var testNumber = ""

    var body: some View {
        Form {
            Picker("Mode", selection: $mode) {
                Text("Click-to-chat (you press Send)").tag("click_to_chat")
                Text("Automatic (WhatsApp Cloud API)").tag("cloud_api")
            }
            if mode == "cloud_api" {
                Section("Cloud API") {
                    TextField("Phone number ID", text: $phoneID)
                    SecretField(title: "Token", name: "whatsapp_token", prompt: "Permanent System User token")
                    TextField("Template", text: $template)
                    TextField("Template language", text: $lang)
                    TextField("Graph API version", text: $version)
                }
            } else {
                Text("WhatsApp opens with the message typed for each recipient; press Send. Nothing to set up.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            HStack {
                Button("Save") {
                    Task {
                        await state.setConfig([
                            "whatsapp_mode": mode, "wa_phone_number_id": phoneID,
                            "wa_template": template, "wa_template_lang": lang, "wa_api_version": version,
                        ])
                    }
                }
                Spacer()
            }
            Section("Send test") {
                HStack {
                    TextField("Number", text: $testNumber, prompt: Text("+8801712345678"))
                    Button("Send test") { Task { await state.testWhatsApp(testNumber) } }
                        .disabled(testNumber.isEmpty || state.busy != nil)
                }
                Text("Save first: the test uses the saved settings.").font(.caption).foregroundStyle(.secondary)
            }
            ActionStatus()
        }
        .formStyle(.grouped)
        .onAppear(perform: load)
        .onChange(of: state.config?.whatsappMode) { load() }
    }

    private func load() {
        guard let c = state.config else { return }
        mode = c.whatsappMode
        phoneID = c.waPhoneNumberId
        template = c.waTemplate
        lang = c.waTemplateLang
        version = c.waApiVersion
    }
}

struct EmailTab: View {
    @EnvironmentObject var state: AppState
    @State private var mode = "drive_invite"
    @State private var host = ""
    @State private var port = "587"
    @State private var user = ""
    @State private var from = ""
    @State private var testAddress = ""

    var body: some View {
        Form {
            Picker("Mode", selection: $mode) {
                Text("Drive share invite (no setup)").tag("drive_invite")
                Text("My mail server (SMTP)").tag("smtp")
            }
            if mode == "smtp" {
                Section("SMTP") {
                    TextField("Host", text: $host)
                    TextField("Port", text: $port)
                    TextField("User", text: $user)
                    SecretField(title: "Password", name: "smtp_password", prompt: "App password")
                    TextField("From", text: $from)
                }
            } else {
                Text("Google emails each recipient a Drive share invite with your message.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            HStack {
                Button("Save") {
                    Task {
                        await state.setConfig([
                            "email_mode": mode, "smtp_host": host, "smtp_port": port,
                            "smtp_user": user, "smtp_from": from,
                        ])
                    }
                }
                Spacer()
            }
            if mode == "smtp" {
                Section("Send test") {
                    HStack {
                        TextField("Address", text: $testAddress, prompt: Text("you@example.com"))
                        Button("Send test") { Task { await state.testEmail(testAddress) } }
                            .disabled(testAddress.isEmpty || state.busy != nil)
                    }
                }
            }
            ActionStatus()
        }
        .formStyle(.grouped)
        .onAppear(perform: load)
        .onChange(of: state.config?.emailMode) { load() }
    }

    private func load() {
        guard let c = state.config else { return }
        mode = c.emailMode
        host = c.smtpHost
        port = String(c.smtpPort)
        user = c.smtpUser
        from = c.smtpFrom
    }
}

struct GeneralTab: View {
    @EnvironmentObject var state: AppState
    @State private var message = ""
    @State private var parent = ""
    @State private var share = "auto"
    @State private var country = ""
    @State private var localCopy = true

    var body: some View {
        Form {
            Section("Message") {
                TextField("Message template", text: $message, axis: .vertical)
                    .lineLimit(2...4)
                Text("{title} is the script's title and {link} the folder link.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Google Drive") {
                TextField("Parent folder ID", text: $parent, prompt: Text("Empty: My Drive"))
                Picker("Sharing", selection: $share) {
                    Text("Automatic: viewers by email; link sharing only for WhatsApp").tag("auto")
                    Text("Anyone with the link can view").tag("anyone_with_link")
                    Text("Private").tag("private")
                }
            }
            Section("Recipients") {
                TextField("Default country code", text: $country, prompt: Text("880"))
                Text("Needed for numbers written with a leading 0, like 01712345678.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Toggle("Save the MP3 next to the script", isOn: $localCopy)
            HStack {
                Button("Save") {
                    Task {
                        await state.setConfig([
                            "message_template": message, "drive_parent_folder": parent,
                            "share_mode": share, "default_country_code": country,
                            "save_local_copy": localCopy ? "true" : "false",
                        ])
                    }
                }
                Spacer()
            }
            ActionStatus()
            if let s = state.status {
                Text("Scriptcast \(s.version) (\(s.commit)) · secrets in \(s.secretsBackend) · settings in \(s.configPath)")
                    .font(.caption).foregroundStyle(.secondary).textSelection(.enabled)
            }
        }
        .formStyle(.grouped)
        .onAppear(perform: load)
        .onChange(of: state.config?.messageTemplate) { load() }
    }

    private func load() {
        guard let c = state.config else { return }
        message = c.messageTemplate
        parent = c.driveParentFolder
        share = c.shareMode
        country = c.defaultCountryCode
        localCopy = c.saveLocalCopy
    }
}
