import AppKit
import SwiftUI

@main
struct ScriptcastApp: App {
    @StateObject private var state = AppState()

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
