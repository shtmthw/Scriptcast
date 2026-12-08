import Foundation

// The Go core (`scriptcast`) does all the work; this file runs it and
// decodes its JSON events. Secrets only ever travel on the core's stdin.

/// One line of `--json` output.
struct CoreEvent: Decodable {
    let type: String
    let job: Int?
    let step: String?
    let state: String?
    let code: String?
    let message: String?
    let progress: Double?
    let url: String?
    let ok: Bool?
}

/// Decodes the `data` of a result event as T.
private struct ResultEnvelope<T: Decodable>: Decodable {
    let data: T
}

/// A finished core command: its exit code, every event, and the raw lines
/// so results can be decoded into the right type.
struct CoreOutput {
    var exitCode: Int32 = 0
    var events: [CoreEvent] = []
    var lines: [Data] = []
    var stderr: String = ""

    var ok: Bool { exitCode == 0 }

    /// The first error event, if any.
    var error: CoreEvent? { events.first { $0.type == "error" } }

    /// A short message for a failed command.
    var failureMessage: String {
        if let e = error, let m = e.message, !m.isEmpty { return m }
        let s = stderr.trimmingCharacters(in: .whitespacesAndNewlines)
        if !s.isEmpty { return s }
        return "The Scriptcast core exited with code \(exitCode)"
    }

    /// The data of the first result event, decoded as T.
    func result<T: Decodable>(_ type: T.Type) -> T? {
        results(type).first
    }

    /// The data of every result event, decoded as T.
    func results<T: Decodable>(_ type: T.Type) -> [T] {
        var out: [T] = []
        for (i, e) in events.enumerated() where e.type == "result" {
            if let v = try? Core.decoder.decode(ResultEnvelope<T>.self, from: lines[i]) {
                out.append(v.data)
            }
        }
        return out
    }
}

enum CoreError: LocalizedError {
    case notFound
    var errorDescription: String? {
        "The Scriptcast core (scriptcast) is missing from the app. Reinstall Scriptcast with the one-line installer."
    }
}

/// Runs the core. One instance per command.
final class Core {
    static let decoder: JSONDecoder = {
        let d = JSONDecoder()
        d.keyDecodingStrategy = .convertFromSnakeCase
        return d
    }()

    /// The core inside the app bundle (Contents/Helpers/scriptcast), else a
    /// development copy. It is not in Contents/MacOS: on a case-insensitive
    /// disk that name is the GUI's own executable.
    static func executableURL() -> URL? {
        let helper = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/scriptcast")
        if FileManager.default.isExecutableFile(atPath: helper.path) {
            return helper
        }
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        for p in ["\(home)/.local/bin/scriptcast", "/opt/homebrew/bin/scriptcast", "/usr/local/bin/scriptcast"] {
            if FileManager.default.isExecutableFile(atPath: p) {
                return URL(fileURLWithPath: p)
            }
        }
        return nil
    }

    private var process: Process?
    private let lock = NSLock()

    /// Stops the running command: SIGTERM, which the core turns into a
    /// clean cancel within 2 seconds.
    func cancel() {
        if let p = currentProcess(), p.isRunning {
            p.terminate()
        }
    }

    private func currentProcess() -> Process? {
        lock.lock()
        defer { lock.unlock() }
        return process
    }

    private func setProcess(_ p: Process?) {
        lock.lock()
        defer { lock.unlock() }
        process = p
    }

    /// Runs `scriptcast args...`. `stdin` (a secret) is written to the
    /// core's standard input, then closed; it never goes into arguments or
    /// the environment. `onEvent` is called on the main actor for each
    /// event as it arrives.
    func run(_ args: [String], stdin: String? = nil, onEvent: (@MainActor (CoreEvent) -> Void)? = nil) async -> CoreOutput {
        var output = CoreOutput()
        guard let url = Core.executableURL() else {
            output.exitCode = 127
            output.stderr = CoreError.notFound.errorDescription ?? ""
            return output
        }
        let p = Process()
        p.executableURL = url
        p.arguments = args
        let out = Pipe()
        let err = Pipe()
        let input = Pipe()
        p.standardOutput = out
        p.standardError = err
        p.standardInput = input

        do {
            try p.run()
        } catch {
            output.exitCode = 126
            output.stderr = "Cannot start the Scriptcast core: \(error.localizedDescription)"
            return output
        }
        setProcess(p)

        if let s = stdin {
            input.fileHandleForWriting.write(Data(s.utf8))
        }
        try? input.fileHandleForWriting.close()

        let errHandle = err.fileHandleForReading
        let errTask = Task.detached { () -> Data in
            (try? errHandle.readToEnd()) ?? Data()
        }

        do {
            for try await line in out.fileHandleForReading.bytes.lines {
                let data = Data(line.utf8)
                guard let ev = try? Core.decoder.decode(CoreEvent.self, from: data) else { continue }
                output.events.append(ev)
                output.lines.append(data)
                if let onEvent = onEvent {
                    await onEvent(ev)
                }
            }
        } catch {
            // The pipe broke; the exit code below tells what happened.
        }
        let errData = await errTask.value
        output.stderr = String(decoding: errData, as: UTF8.self)
        p.waitUntilExit()
        output.exitCode = p.terminationStatus
        setProcess(nil)
        return output
    }
}

// MARK: - Data the core returns (see docs/PROGRESS.md for every field)

struct SecretStatus: Decodable, Hashable {
    let name: String
    let set: Bool
    let source: String?
}

struct Connected: Decodable {
    let elevenlabs: Bool
    let google: Bool
    let whatsappCloudApi: Bool
    let smtp: Bool
}

struct StatusData: Decodable {
    let version: String
    let commit: String
    let configPath: String
    let secretsBackend: String
    let secretsWarning: String?
    let secretsDetail: String?
    let secrets: [SecretStatus]
    let connected: Connected
    let googleClient: String
    let whatsappMode: String
    let emailMode: String
}

struct ConfigData: Decodable {
    var elevenModel: String
    var elevenVoice: String
    var elevenOutputFormat: String
    var googleClientId: String
    var driveParentFolder: String
    var driveFullAccess: Bool
    var shareMode: String
    var saveLocalCopy: Bool
    var whatsappMode: String
    var waPhoneNumberId: String
    var waTemplate: String
    var waTemplateLang: String
    var waApiVersion: String
    var defaultCountryCode: String
    var emailMode: String
    var smtpHost: String
    var smtpPort: Int
    var smtpUser: String
    var smtpFrom: String
    var messageTemplate: String
}

struct Voice: Decodable, Hashable, Identifiable {
    let voiceId: String
    let name: String
    let category: String?
    var id: String { voiceId }
}

struct VoicesData: Decodable {
    let voices: [Voice]
}

struct ElevenModel: Decodable, Hashable, Identifiable {
    let modelId: String
    let name: String
    let maxCharacters: Int?
    var id: String { modelId }
}

struct ModelsData: Decodable {
    let models: [ElevenModel]
}

struct QuotaData: Decodable {
    let available: Bool
    let charactersLeft: Int?
    let message: String?
}

struct Preview: Decodable, Hashable {
    let file: String
    let title: String
    let hasHeader: Bool
    let voice: String
    let model: String
    let language: String
    let effectiveModel: String
    let effectiveVoice: String
    let whatsapp: [String]
    let email: [String]
    let characters: Int
    let requests: Int
    let mp3Path: String
    let warnings: [String]
}

struct Grant: Decodable, Hashable {
    let type: String
    let role: String
    let emailAddress: String?
    let error: String?
}

struct Delivery: Decodable, Hashable {
    let channel: String
    let to: String
    let status: String
    let detail: String?
}

struct RunResult: Decodable {
    let file: String
    let title: String
    let ok: Bool
    let dryRun: Bool?
    let voice: String?
    let model: String
    let characters: Int
    let requests: Int
    let creditsLeft: Int?
    let mp3Path: String?
    let folderId: String?
    let folderUrl: String?
    /// The client folder's actual name (in a dry run, the name typed,
    /// normalised); nil from a core older than client folders.
    let client: String?
    /// The client folder; nil in a dry run.
    let clientFolderId: String?
    let sharing: [Grant]?
    let deliveries: [Delivery]
}

/// A client folder in Drive, from `clients --json`.
struct ClientFolder: Decodable, Hashable, Identifiable {
    let name: String
    let id: String
    let url: String
}

struct ClientsData: Decodable {
    let clients: [ClientFolder]
}

struct AuthData: Decodable {
    let connected: Bool
    let email: String?
    let name: String?
    let scope: String?
}
