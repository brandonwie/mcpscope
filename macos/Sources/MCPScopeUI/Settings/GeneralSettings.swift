import AppKit
import MCPScopeCore
import SwiftUI

/// When the app and its service run.
struct GeneralSettings: View {
    @Environment(AppStore.self) private var store
    let loginItem: (any LoginItemManaging)?

    var body: some View {
        Section("General") {
            if let loginItem { LoginItemRow(loginItem: loginItem) }
            MenuBarIconRow()
            if store.canKeepRunning { ServiceRow() }
            SettingsProblem(item: .global(.service))
            SettingsProblem(item: .global(.migration))
        }
    }
}

/// macOS keeps this choice, and the user can also change it in System Settings. So the row asks for it again when
/// the user comes back to the app.
private struct LoginItemRow: View {
    let loginItem: any LoginItemManaging
    @State private var isOn = false
    @State private var problem: String?

    var body: some View {
        OptionRow("Open at login", isOn: Binding { isOn } set: { change(to: $0) })
            .onAppear { isOn = loginItem.isEnabled }
            .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in
                isOn = loginItem.isEnabled
                if isOn { problem = nil }
            }
        if let problem { FactRow(problem, nil, glyph: .problem) {} }
    }

    private func change(to on: Bool) {
        isOn = on
        do {
            try loginItem.setEnabled(on)
            problem = nil
        } catch {
            problem = error.localizedDescription
        }
        // The switch must have moved before it can move back.
        Task { isOn = loginItem.isEnabled }
    }
}

private struct MenuBarIconRow: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        @Bindable var preferences = store.preferences
        OptionRow("Show in the menu bar", preferences.showsMenuBarIcon ? nil : "Without the icon, open MCPScope again to get its window.",
                  isOn: $preferences.showsMenuBarIcon)
    }
}

private struct ServiceRow: View {
    @Environment(AppStore.self) private var store
    @State private var asksToTurnOff = false

    var body: some View {
        let isPending = store.isPending(.global(.service)), isMoving = store.isPending(.global(.migration))
        let note = ServiceNote(store.service, state: isPending ? .starting : store.serviceState,
                               problem: store.startObstacle ?? store.serviceProblem, hasOldData: store.hasLegacyHome)
        OptionRow("Keep the service running when MCPScope is closed", note.repair == nil ? note.text : nil, isPending: isPending,
                  isOn: Binding { store.keepsRunning } set: { isOn in
                      if isOn { store.setKeepsRunning(true) } else { asksToTurnOff = true }
                  })
            .confirmationDialog("Stop the service when you quit?", isPresented: $asksToTurnOff) {
                Button("Turn Off") { store.setKeepsRunning(false) }
                Button("Cancel", role: .cancel) {}
            } message: {
                Text("The service restarts now. From then on it runs only while MCPScope is open, and your agents lose these tools when you quit.")
            }
            .disabled(note.repair == .moveData || store.startObstacle != nil || store.service == nil)
        if let repair = note.repair {
            FactRow(note.text, nil, glyph: note.isCritical ? .critical : .problem) {
                switch repair {
                case .start: Button("Start") { store.startService() }
                case .restart: Button("Restart") { store.restartService() }
                case .showDetails: Button("Show Details") { store.show(.health) }
                case .register: Button("Try Again") { store.setKeepsRunning(true) }
                case .moveData:
                    LateProgress(isActive: isMoving)
                    Button("Move Data…") {
                        // The main window asks the question, and it can be behind this one. It has room for only one form.
                        if store.show(store.route) { store.askToMoveData() }
                    }
                    .disabled(isMoving)
                }
            }
        }
    }
}
