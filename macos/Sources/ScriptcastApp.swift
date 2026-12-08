import AppKit
import SwiftUI

@main
struct ScriptcastApp: App {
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
