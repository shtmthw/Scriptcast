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
    ///
    /// Nothing here waits on a thread. This used to end with waitUntilExit(),
    /// which sleeps in the current thread's run loop until the exit wakes it.
    /// After an await, a Swift task can resume on another worker thread, and
    /// then the wakeup did not always reach it: on CI the core had exited and
    /// been reaped, yet the app sat in -[NSConcreteTask waitUntilExit] for
    /// good. readToEnd() in a detached task and FileHandle.bytes also held
    /// one of the few shared worker threads (one per CPU) while waiting. Now
    /// the exit status comes from terminationHandler, and the pipes are read
    /// by dispatch callbacks as data arrives.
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

        // Set up before run(), so neither the exit nor any output is missed.
        let exited = Pending<Int32>()
        p.terminationHandler = { exited.resolve($0.terminationStatus) }
        let lines = Core.lines(of: out.fileHandleForReading)
        let errData = Core.readAll(err.fileHandleForReading)

        do {
            try p.run()
        } catch {
            out.fileHandleForReading.readabilityHandler = nil
            err.fileHandleForReading.readabilityHandler = nil
            output.exitCode = 126
            output.stderr = "Cannot start the Scriptcast core: \(error.localizedDescription)"
            return output
        }
        setProcess(p)

        if let s = stdin {
            input.fileHandleForWriting.write(Data(s.utf8))
        }
        try? input.fileHandleForWriting.close()

        for await line in lines {
            guard let ev = try? Core.decoder.decode(CoreEvent.self, from: line) else { continue }
            output.events.append(ev)
            output.lines.append(line)
            if let onEvent = onEvent {
                await onEvent(ev)
            }
        }
        let errBytes = await errData.value
        output.stderr = String(decoding: errBytes, as: UTF8.self)
        output.exitCode = await exited.value
        // The pipes' file handles must outlive their readers.
        withExtendedLifetime((out, err)) {}
        setProcess(nil)
        return output
    }

    /// The core's stdout as lines, split on "\n" only. (`bytes.lines` also
    /// splits at U+0085, U+2028 and U+2029, and Go's JSON leaves U+0085
    /// unescaped inside strings, so such an event came apart.)
    private static func lines(of handle: FileHandle) -> AsyncStream<Data> {
        AsyncStream { continuation in
            let pending = PipeBytes()
            PipeReader.start(handle, onData: { chunk in
                pending.data.append(chunk)
                while let newline = pending.data.firstIndex(of: 0x0A) {
                    continuation.yield(Data(pending.data[pending.data.startIndex..<newline]))
                    pending.data.removeSubrange(pending.data.startIndex...newline)
                }
            }, onEnd: {
                if !pending.data.isEmpty {
                    continuation.yield(pending.data)
                }
                continuation.finish()
            })
        }
    }

    /// Everything read from `handle` up to end of file.
    private static func readAll(_ handle: FileHandle) -> Pending<Data> {
        let result = Pending<Data>()
        let buffer = PipeBytes()
        PipeReader.start(handle, onData: { buffer.data.append($0) }, onEnd: { result.resolve(buffer.data) })
        return result
    }
}

/// Bytes gathered by one PipeReader; only its callbacks touch them.
private final class PipeBytes {
    var data = Data()
}

/// Reads a pipe from FileHandle's readability callback: one read(2) each
/// time data (or end of file) is waiting, so it never blocks a thread.
/// `onData` gets the chunks in order, then `onEnd` is called once.
private final class PipeReader: @unchecked Sendable {
    private let lock = NSLock()
    private var chunk = [UInt8](repeating: 0, count: 64 * 1024)
    private var ended = false
    private let onData: (Data) -> Void
    private let onEnd: () -> Void

    private init(onData: @escaping (Data) -> Void, onEnd: @escaping () -> Void) {
        self.onData = onData
        self.onEnd = onEnd
    }

    static func start(_ handle: FileHandle, onData: @escaping (Data) -> Void, onEnd: @escaping () -> Void) {
        let reader = PipeReader(onData: onData, onEnd: onEnd)
        handle.readabilityHandler = { h in reader.readable(h) }
    }

    private func readable(_ h: FileHandle) {
        lock.lock()
        defer { lock.unlock() }
        if ended { return }
        let fd = h.fileDescriptor
        let n = chunk.withUnsafeMutableBytes { Darwin.read(fd, $0.baseAddress, $0.count) }
        if n > 0 {
            onData(Data(chunk[0..<n]))
            return
        }
        if n < 0 && (errno == EINTR || errno == EAGAIN) {
            return
        }
        // End of file, or the pipe failed: either way nothing more comes.
        ended = true
        h.readabilityHandler = nil
        onEnd()
    }
}

/// A value that arrives once, from any thread, and is awaited without
/// holding a thread.
private final class Pending<Value: Sendable>: @unchecked Sendable {
    private let lock = NSLock()
    private var result: Value?
    private var waiter: CheckedContinuation<Value, Never>?

    func resolve(_ value: Value) {
        lock.lock()
        if result != nil {
            lock.unlock()
            return
        }
        result = value
        let w = waiter
        waiter = nil
        lock.unlock()
        w?.resume(returning: value)
    }

    var value: Value {
        get async {
            await withCheckedContinuation { (c: CheckedContinuation<Value, Never>) in
                lock.lock()
                if let r = result {
                    lock.unlock()
                    c.resume(returning: r)
                } else {
                    waiter = c
                    lock.unlock()
                }
            }
        }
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
