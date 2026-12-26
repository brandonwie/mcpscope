import Foundation
import MCPScopeCore

/// What the settings say about the service, below the switch that keeps it running.
public struct ServiceNote: Equatable, Sendable {
    public enum Repair: Equatable, Sendable {
        case start
        /// The service hangs.
        case restart
        /// Only the user can repair what keeps the service from starting. Health says how.
        case showDetails
        /// macOS knows the service, but does not run it. Another one answers, which stops with the app.
        case register
        /// The files of version 0.2 are at their old place, and the service does not start before they move.
        case moveData
    }

    public let text: String
    /// Nil when nothing is wrong.
    public let repair: Repair?
    /// Agents cannot use any server now.
    public let isCritical: Bool

    /// - Parameters:
    ///   - state: `.starting` also while the user changes how the service runs.
    ///   - problem: Why the service does not run, or what would keep it from starting again.
    public init(_ service: ServiceStatus?, state: ServiceState, problem: AttentionItem? = nil, hasOldData: Bool = false) {
        let isRegistered = service?.installed ?? false
        // The title about the service itself would only say again that it cannot start.
        let obstacle = problem.flatMap { problem in
            !problem.keepsServiceFromStarting ? nil : problem.code == "service_offline" ? problem.detail : problem.title + "."
        }
        isCritical = state.glyph == .critical || hasOldData
        switch state {
        case _ where hasOldData: (text, repair) = ("Your data must move once. Then the service can start.", .moveData)
        case .reading, .starting: (text, repair) = (state.label, nil)
        case .notRunning: (text, repair) = ("\(state.title).", .start)
        case .notAnswering: (text, repair) = ("\(state.title).", .restart)
        case .cannotStart:
            // A second try can help when the service has ended with an error, for example because of another program.
            (text, repair) = obstacle.map { ("\(state.title). \($0)", .showDetails) } ?? ("\(state.title). \(problem?.detail ?? "")", .start)
        case .unknown: (text, repair) = ("\(state.title), so it does not know if the service runs.", .showDetails)
        case _ where obstacle != nil:
            (text, repair) = ("The service still works, but \(problem?.afterRestart ?? ""). \(obstacle ?? "")", .showDetails)
        case .needsRestart: (text, repair) = ("\(state.title). It runs a different version of MCPScope.", .restart)
        case _ where service == nil: (text, repair) = (ServiceState.reading.label, nil)
        case _ where isRegistered && service?.loaded == false:
            (text, repair) = ("macOS did not load the service, so it still stops when you quit MCPScope.", .register)
        case _ where isRegistered: (text, repair) = ("The service runs in the background. A change restarts it.", nil)
        default: (text, repair) = ("The service stops when you quit MCPScope. A change restarts it.", nil)
        }
    }
}

/// What the settings say about the command `mcpscope` in the Terminal, and what their button does.
public struct CommandLineToolNote: Equatable, Sendable {
    public enum Action: Equatable, Sendable {
        case install, replace, remove
        /// Only the user can decide what happens to a file of somebody else.
        case showFile
    }

    public let title: String
    public let text: String
    public let action: Action
    /// The user must do something before the command works.
    public let isProblem: Bool

    public init(_ link: CLILinkStatus) {
        let path = (link.linkPath as NSString).abbreviatingWithTildeInPath
        if link.installed {
            let folder = (path as NSString).deletingLastPathComponent
            (title, action, isProblem) = ("Installed", .remove, !link.inShellPath)
            text = path + (link.inShellPath ? "" : ". Your shell does not find it there. Add \(folder) to the PATH in the settings of your shell.")
        } else if link.conflict {
            (title, action, isProblem) = ("Not installed", .showFile, true)
            text = "Another file has the place \(path). Move it away, then install the command here."
        } else if let copy = link.otherCopy {
            (title, action, isProblem) = ("Installed by another copy of MCPScope", .replace, false)
            text = "The command mcpscope starts \((copy as NSString).abbreviatingWithTildeInPath)."
        } else {
            (title, action, isProblem) = ("Not installed", .install, false)
            text = "Adds the command mcpscope to the Terminal."
        }
    }

    /// The question before the app replaces the link to another copy.
    public static func replacement(of link: CLILinkStatus) -> String {
        "\((link.linkPath as NSString).abbreviatingWithTildeInPath) belongs to another copy of MCPScope. The Terminal will use the one in "
            + "this app. The other copy stays on disk."
    }
}

/// The versions of the parts of MCPScope: one line to read, and more to paste into a bug report.
public struct VersionNote: Equatable, Sendable {
    public let line: String
    public let report: String

    /// - Parameters:
    ///   - app: The version of the app that runs. `VersionInfo` knows only the one in the Applications folder.
    ///   - service: Only a service that answers has a version.
    public init(_ versions: VersionInfo, app: String?, service: ServiceState, system: String) {
        func part(_ name: String, _ version: String?, _ commit: String? = nil) -> String? {
            guard let version, !version.isEmpty else { return nil }
            return "\(name) \(version)" + (commit.map { $0.isEmpty ? "" : " (\($0))" } ?? "")
        }
        let app = app ?? versions.appVersion
        let parts = [part("App", app), part("command line tool", versions.cliVersion), part("service", versions.daemonVersion)].compactMap { $0 }
        line = parts.joined(separator: ", ") + (versions.daemonVersion?.isEmpty == false ? "" : ". \(service.title).")
        report = [part("MCPScope", app), part("Command line tool", versions.cliVersion, versions.cliCommit),
                  part("Service", versions.daemonVersion, versions.daemonCommit) ?? "Service: \(service.fact.lowercased())", "macOS \(system)"]
            .compactMap { $0 }.joined(separator: "\n")
    }
}
