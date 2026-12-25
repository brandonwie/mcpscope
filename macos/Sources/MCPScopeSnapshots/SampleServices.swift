import Foundation
import MCPScopeCore
import MCPScopeUI

/// The app's own service, for pictures. It does nothing.
final class SampleDaemon: DaemonManaging {
    let supportsLaunchAgent = true
    let whyItEnded: String? = nil
    func ensureRunning(afterUninstall: Bool) async {}
    func stopForHandoff() async throws {}
    func restartAfterMigration(using backend: any Backend) async -> String? { nil }
}

final class SampleLoginItem: LoginItemManaging {
    private(set) var isEnabled = true
    func setEnabled(_ on: Bool) throws { isEnabled = on }
}

/// Keeps the choices of one scene in memory. No scene sees what another one has chosen, and nothing stays in the Library
/// folder of the user.
final class SampleDefaults: UserDefaults {
    private var values: [String: Any] = [:]
    override func object(forKey key: String) -> Any? { values[key] }
    override func string(forKey key: String) -> String? { values[key] as? String }
    override func set(_ value: Any?, forKey key: String) { values[key] = value }
    override func set(_ value: Bool, forKey key: String) { values[key] = value }
}
