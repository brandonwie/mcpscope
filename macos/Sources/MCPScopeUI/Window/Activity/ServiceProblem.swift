import MCPScopeCore
import SwiftUI

/// A problem of MCPScope as a whole, in the place of a list that it leaves empty.
struct ServiceProblem: View {
    @Environment(AppStore.self) private var store
    let problem: AttentionItem

    var body: some View {
        EmptyPage(problem.heading, symbol: "exclamationmark.octagon", text: problem.explanation) {
            Button(problem.buttonTitle) { store.fix(problem) }
                .buttonStyle(.borderedProminent)
                .disabled(store.isFixing(problem))
        }
    }
}

/// Something that MCPScope could not read, in the place of its list.
struct ReadingProblem: View {
    let title: String
    let error: String
    let readAgain: () -> Void

    var body: some View {
        EmptyPage(title, symbol: "exclamationmark.triangle", text: error) {
            Button("Try Again", action: readAgain).buttonStyle(.borderedProminent)
        }
    }
}

extension AppStore {
    /// Why nothing works: the service does not run, or something keeps it from starting, such as damaged settings.
    public var serviceProblem: AttentionItem? {
        attention.first { $0.severity == .critical && $0.server == nil && $0.repo == nil }
    }

    /// MCPScope cannot use its settings now.
    private var settingsProblem: AttentionItem? { serviceProblem.flatMap { $0.leavesSettings ? nil : $0 } }

    /// The problem that hides the servers of the user.
    public var problemHidingServers: AttentionItem? { servers.isEmpty ? settingsProblem : nil }

    /// Why MCPScope refuses every change now, also a restore: it cannot use its settings. Disable the controls for that, and
    /// give this as their help.
    public var settingsObstacle: String? { settingsProblem.map { "\($0.title)." } }

    /// What the user has to repair before the service can start. A button that starts it would only fail. The service can still
    /// run, with what it has in its memory. Then a restart would end it for good.
    public var startObstacle: AttentionItem? { attention.first(where: \.keepsServiceFromStarting) }

    /// False while MCPScope could not connect a repository, import a server or write a config file: its settings are damaged or
    /// from a newer version, or they wait in an old folder.
    public var canUseSettings: Bool { !hasLegacyHome && settingsObstacle == nil }
}

extension AttentionItem {
    /// MCPScope still knows the servers and the repositories of the user, because it reads them from its settings and not
    /// from the service. That is also true when no button can start the service.
    var leavesSettings: Bool { action == .startService || action == .restartService || ["service_offline", "key_store_damaged"].contains(code) }

    /// Without its key store a service that runs still works, so that is not critical then.
    var keepsServiceFromStarting: Bool {
        action == nil && server == nil && repo == nil && (severity == .critical || code == "key_store_damaged")
    }

    /// What a restart would do to a service that still works. Its key store can open, but nobody can save in it. The status has
    /// the same code for that, but another title, and the command line tool refuses that restart too.
    var afterRestart: String {
        code == "key_store_damaged" && title.contains("cannot save") ? "a new one could miss sign-ins" : "it could not start again"
    }
}
