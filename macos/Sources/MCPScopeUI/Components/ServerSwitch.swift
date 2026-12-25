import MCPScopeCore
import SwiftUI

/// The switch of one server in one repo. It moves at once, and it moves back when the change fails.
struct ServerSwitch: View {
    @Environment(AppStore.self) private var store
    let server: RepoServerRow
    let repo: RepoRow
    /// What VoiceOver says. A list of repositories passes the name of the repository.
    var label: String?

    var body: some View {
        HStack(spacing: 6) {
            LateProgress(isActive: store.isPending(.serverInRepo(server: server.name, repo: repo.slug)))
            Toggle(label ?? server.name, isOn: Binding(
                get: { server.enabled },
                set: { store.setServer(server.name, in: repo.slug, on: $0) }
            ))
            .toggleStyle(.switch)
            .labelsHidden()
            // In a form of macOS 27, a switch without a visible label has no action for VoiceOver.
            .accessibilityAction { store.setServer(server.name, in: repo.slug, on: !server.enabled) }
        }
    }
}

/// A small spinner for work that takes longer than a moment. Quick work shows nothing, so nothing flickers.
struct LateProgress: View {
    let isActive: Bool
    @State private var isLate = false

    var body: some View {
        ProgressView()
            .controlSize(.mini)
            .opacity(isActive && isLate ? 1 : 0)
            .accessibilityHidden(!(isActive && isLate))
            .task(id: isActive) {
                isLate = false
                guard isActive else { return }
                try? await Task.sleep(for: .milliseconds(600))
                isLate = !Task.isCancelled
            }
    }
}
