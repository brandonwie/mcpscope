import MCPScopeCore
import SwiftUI

/// A problem of MCPScope as a whole, in the place of a list that it leaves empty.
struct ServiceProblem: View {
    @Environment(AppStore.self) private var store
    let problem: AttentionItem

    var body: some View {
        ContentUnavailableView {
            Label(problem.title, systemImage: "exclamationmark.octagon")
        } description: {
            Text(problem.detail).textSelection(.enabled)
        } actions: {
            Button(problem.buttonTitle) { store.fix(problem) }
                .buttonStyle(.borderedProminent)
                .disabled(store.isFixing(problem))
        }
    }
}

extension AppStore {
    /// Why nothing works: the service does not run, the settings are damaged, or old data must move first.
    public var serviceProblem: AttentionItem? {
        attention.first { $0.severity == .critical && $0.server == nil && $0.repo == nil }
    }

    /// The problem that hides the servers of the user. A stopped service hides none, because MCPScope reads them from
    /// its settings.
    public var problemHidingServers: AttentionItem? {
        guard servers.isEmpty, let problem = serviceProblem else { return nil }
        return problem.action == .startService || problem.action == .restartService ? nil : problem
    }
}
