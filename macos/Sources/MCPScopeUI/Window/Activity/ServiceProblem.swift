import MCPScopeCore
import SwiftUI

/// A problem of MCPScope as a whole, in the place of a list that it leaves empty.
struct ServiceProblem: View {
    @Environment(AppStore.self) private var store
    let problem: AttentionItem

    var body: some View {
        EmptyPage(problem.title, symbol: "exclamationmark.octagon", text: problem.detail) {
            Button(problem.buttonTitle) { store.fix(problem) }
                .buttonStyle(.borderedProminent)
                .disabled(store.isFixing(problem))
        }
    }
}

extension AppStore {
    /// Why nothing works: the service does not run, or something keeps it from starting, such as damaged settings.
    public var serviceProblem: AttentionItem? {
        attention.first { $0.severity == .critical && $0.server == nil && $0.repo == nil }
    }

    /// The problem that hides the servers of the user.
    public var problemHidingServers: AttentionItem? {
        servers.isEmpty ? serviceProblem.flatMap { $0.leavesSettings ? nil : $0 } : nil
    }

    /// What the user has to repair before the service can start. A button that starts it would only fail.
    public var startObstacle: AttentionItem? { serviceProblem.flatMap { $0.action == nil ? $0 : nil } }
}

extension AttentionItem {
    /// MCPScope still knows the servers and the repositories of the user, because it reads them from its settings and not
    /// from the service.
    var leavesSettings: Bool { action == .startService || action == .restartService || code == "key_store_damaged" }
}
