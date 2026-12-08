import AppKit
import SwiftUI

@main
struct ScriptcastApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var appDelegate
    @StateObject private var state = AppState()

    init() {
        if let file = SelfTest.requestedFile() {
            Task { @MainActor in
                let code = await SelfTest.run(file: file)
                exit(code)
            }
        } else if let dir = Snapshots.requestedDirectory() {
            Task { @MainActor in
                Snapshots.run(into: dir)
                exit(0)
            }
        }
    }

    var body: some Scene {
        Window("Scriptcast", id: "main") {
            MainView()
                .environmentObject(state)
                .onAppear { appDelegate.state = state }
        }
        .defaultSize(width: 640, height: 760)
        .commands {
            CommandGroup(replacing: .newItem) {}
        }

        Settings {
            SettingsView()
                .environmentObject(state)
        }
    }
}

/// Asks before quitting in the middle of a run. Stopping the core itself is
/// AppState's job (it watches willTerminateNotification), so the core never
/// keeps spending credits after the app is gone.
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    weak var state: AppState?

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        guard let state = state, state.running else { return .terminateNow }
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = "A run is in progress"
        alert.informativeText = "Quitting cancels it. Scripts that already finished keep their files and links; the one in progress stops before its next step."
        alert.addButton(withTitle: "Keep Running")
        alert.addButton(withTitle: "Cancel Run and Quit")
        return alert.runModal() == .alertSecondButtonReturn ? .terminateNow : .terminateCancel
    }
}
