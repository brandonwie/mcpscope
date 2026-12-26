import Foundation
import MCPScopeCore

/// Starts and stops the service that belongs to this app. The app target implements it, because
/// the service is a child process of the app unless it runs as a LaunchAgent.
@MainActor
public protocol DaemonManaging: AnyObject {
    /// False when the app works on a folder of its own (`MCPSCOPE_STATE_DIR` or `MCPSCOPE_HOME`). A LaunchAgent
    /// always serves the normal one.
    var supportsLaunchAgent: Bool { get }
    /// Starts the service unless one already answers. After an uninstall it first waits until the
    /// old service has let go of its socket. One that answers can belong to an app that has just quit, so this also
    /// starts one when that ends within some seconds.
    func ensureRunning(afterUninstall: Bool) async
    /// Why the service that `ensureRunning` has started last did not stay, as a sentence. Nil when it runs, and when
    /// nobody knows. The command line tool can only tell this about a service of launchd.
    var whyItEnded: String? { get }
    /// Stops the app's own service, so that a LaunchAgent can take over. Throws when a service that
    /// this app did not start holds the socket.
    func stopForHandoff() async throws
    /// Restarts the service on the moved files. Returns a warning for the user when that failed.
    func restartAfterMigration(using backend: any Backend) async -> String?
}

/// What the store needs from the app around it and cannot do without AppKit.
@MainActor
public protocol AppHost: AnyObject {
    /// Opens the main window or brings it to the front. The window shows `AppStore.route`.
    func openWindow()
    /// A form, a question or the folder picker is open in the main window.
    var hasOpenSheet: Bool { get }
    /// Opens the settings window or brings it to the front.
    func openSettings()
    /// Closes the menu bar panel, for example after it has opened the window.
    func closePanel()
    /// Quits the app. The app first asks what happens to a service that it runs itself, and it waits for the changes that are not
    /// written yet.
    func quit()
    /// Opens a web page in the browser.
    func open(_ page: URL)
    /// Lets the user pick one folder. Nil when the user cancels. The main window is already open.
    func chooseFolder(title: String, message: String) async -> URL?
}

/// "Open at login". The app target implements it, because macOS can only register the app itself.
@MainActor
public protocol LoginItemManaging: AnyObject {
    /// The user can also change this in System Settings, so read it again when the settings appear.
    var isEnabled: Bool { get }
    /// Throws when macOS refuses. The text of the error says what the user can do.
    func setEnabled(_ on: Bool) throws
}
