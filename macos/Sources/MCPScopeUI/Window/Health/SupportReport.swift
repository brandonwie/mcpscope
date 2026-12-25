import Foundation
import MCPScopeCore

/// A part of MCPScope with its version.
public struct PartVersion: Identifiable, Equatable, Sendable {
    public var id: String { name }
    public let name: String
    public let version: String
    public var commit: String?

    /// - Parameters:
    ///   - app: The version of the app that runs. The app in the Applications folder can be another copy.
    ///   - service: Only a service that answers has a version.
    ///   - isLoading: The versions load for the first time, so nothing is wrong yet.
    public static func all(in versions: VersionInfo?, app: String?, service: ServiceState, isLoading: Bool = false) -> [PartVersion] {
        let unknown = isLoading ? "…" : versions == nil ? "Not known" : "Not found"
        return [
            PartVersion(name: "App", version: app ?? versions?.appVersion ?? unknown),
            PartVersion(name: "Command Line Tool", version: versions?.cliVersion ?? unknown, commit: versions?.cliCommit),
            PartVersion(name: "Service", version: versions.map { $0.daemonVersion ?? service.fact } ?? unknown, commit: versions?.daemonCommit),
        ]
    }

    static var runningApp: String? { Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String }
}

extension AppStore {
    /// The log of the service, beside the folder of its socket. Nil until the state is known.
    public var serviceLogFile: URL? {
        snapshot?.socketPath.map {
            URL(fileURLWithPath: $0).deletingLastPathComponent().deletingLastPathComponent().appendingPathComponent("logs/daemon.log")
        }
    }

    /// The text of Copy Report. People paste it into public pages, so it has only versions, names of checks and
    /// servers, and states. It never has the text of a check, because that can name a folder or an address.
    public func supportReport(app: String?, date: Date = Date()) -> String {
        var lines = ["MCPScope report of \(date.formatted(.iso8601))"]
        lines += PartVersion.all(in: versions.value, app: app, service: serviceState).map { part in
            "\(part.name): \(part.version)" + (part.commit.map { " (\($0))" } ?? "")
        }
        lines += ["macOS: \(ProcessInfo.processInfo.operatingSystemVersionString)", "", "Checks"]
        lines += health.value?.checks.map { check in
            let account = check.server.flatMap(server)?.oauthStatus.map { " (\($0))" } ?? ""
            return "\(check.status)  \(check.name)\(account)"
        } ?? ["No result"]
        if let files = configFiles.value?.files {
            lines += ["", "Config files"]
            lines += Dictionary(grouping: files, by: \.status).sorted { $0.key < $1.key }.map { "\($0.value.count)  \($0.key)" }
        }
        return lines.joined(separator: "\n") + "\n"
    }
}
