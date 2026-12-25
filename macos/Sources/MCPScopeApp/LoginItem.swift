import AppKit
import MCPScopeUI
import ServiceManagement

/// "Open at login". macOS keeps the choice, and the user can also change it in System Settings.
final class LoginItem: LoginItemManaging {
    var isEnabled: Bool { SMAppService.mainApp.status == .enabled }

    func setEnabled(_ on: Bool) throws {
        guard on else { return try SMAppService.mainApp.unregister() }
        let result = Result { try SMAppService.mainApp.register() }
        // After the user has turned the app off in System Settings, only the user can turn it on again.
        if SMAppService.mainApp.status == .requiresApproval {
            SMAppService.openSystemSettingsLoginItems()
            throw NeedsApproval()
        }
        try result.get()
    }

    /// True when macOS starts the app because the user logs in. The event that says so is there only in
    /// `applicationDidFinishLaunching`, neither before nor after it.
    static var startsAppNow: Bool {
        guard let event = NSAppleEventManager.shared().currentAppleEvent, event.eventID == AEEventID(kAEOpenApplication) else { return false }
        return event.paramDescriptor(forKeyword: AEKeyword(keyAEPropData))?.enumCodeValue == OSType(keyAELaunchedAsLogInItem)
    }

    private struct NeedsApproval: LocalizedError {
        var errorDescription: String? { "Allow MCPScope in System Settings > General > Login Items." }
    }
}
