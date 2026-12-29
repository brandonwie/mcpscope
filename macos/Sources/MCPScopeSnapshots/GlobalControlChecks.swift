import AppKit
import ApplicationServices
import MCPScopeUI

/// Inspect and press accessible controls in this process's sample windows.
/// No mouse or keyboard event is sent to the desktop.
@MainActor
private func globalControls(in window: NSWindow) -> [String: AnyObject] {
    guard let root = window.contentView else { return [:] }
    var stack: [Any] = [root]
    var found: [String: AnyObject] = [:]
    var seen = Set<ObjectIdentifier>()
    for _ in 0..<2000 {
        guard let next = stack.popLast() else { break }
        // SwiftUI nodes implement the AppKit accessibility selectors without
        // necessarily declaring conformance to NSAccessibilityProtocol.
        let node = next as AnyObject
        guard seen.insert(ObjectIdentifier(node)).inserted else { continue }
        if let id = node.accessibilityIdentifier?(), id.hasPrefix("global.") { found[id] = node }
        if let children = node.accessibilityChildren?() { stack += children }
    }
    return found
}

@MainActor
func checkGlobalControls(in window: NSWindow, scene: String, store: AppStore) async throws {
    // SwiftUI populates the accessibility tree lazily. Ask for the windows
    // of this process alone, off the main thread that must answer the query.
    let available = await Task.detached {
        let app = AXUIElementCreateApplication(getpid())
        AXUIElementSetMessagingTimeout(app, 2)
        var windows: CFTypeRef?
        return AXUIElementCopyAttributeValue(app, kAXWindowsAttribute as CFString, &windows) == .success
    }.value
    guard available else { throw SceneFailure("accessibility unavailable for the test process") }
    try await Task.sleep(for: .milliseconds(100))

    func control(_ id: String, in target: NSWindow) throws -> AnyObject {
        let controls = globalControls(in: target)
        guard let element = controls[id] else {
            throw SceneFailure("missing \(id), found \(controls.keys.sorted())")
        }
        let size = element.accessibilityFrame?().size ?? .zero
        let minimum: CGSize
        if id.hasPrefix("global.switch.") { minimum = CGSize(width: 92, height: 40) }
        else if id.hasPrefix("global.agent.") { minimum = CGSize(width: 92, height: 38) }
        else if id == "global.confirm" { minimum = CGSize(width: 92, height: 36) }
        else { minimum = CGSize(width: 24, height: 20) }
        guard size.width >= minimum.width && size.height >= minimum.height else {
            throw SceneFailure("small or hidden \(id) control: \(size)")
        }
        return element
    }

    func press(_ id: String, in target: NSWindow) async throws {
        let element = try control(id, in: target)
        guard element.isAccessibilityEnabled?() == true, element.accessibilityPerformPress?() == true else {
            throw SceneFailure("could not activate \(id)")
        }
        try await Task.sleep(for: .milliseconds(350))
    }

    func expectConfirmation(_ enabled: Bool, in target: NSWindow, _ failure: String) throws {
        guard try control("global.confirm", in: target).isAccessibilityEnabled() == enabled else {
            throw SceneFailure(failure)
        }
    }

    func review(_ id: String) async throws -> NSWindow {
        try await press(id, in: window)
        guard let sheet = window.attachedSheet else { throw SceneFailure("\(id) did not open a review") }
        return sheet
    }

    func apply(_ sheet: NSWindow, server: String, enabled: Bool) async throws {
        try await press("global.confirm", in: sheet)
        for _ in 0..<30 where window.attachedSheet != nil { try await Task.sleep(for: .milliseconds(50)) }
        guard window.attachedSheet == nil, store.server(server)?.isGlobal == enabled,
              store.notices.last?.backupID == "sample-" + server else {
            throw SceneFailure("applying \(server) did not refresh the window and offer Undo")
        }
    }

    switch scene {
    case "window-global":
        let first = try await review("global.name.notion")
        try expectConfirmation(true, in: first, "a valid review did not enable its action")
        try await press("global.cancel", in: first)
        guard window.attachedSheet == nil, store.server("notion")?.isGlobal == true, store.notices.isEmpty else {
            throw SceneFailure("Cancel changed a server or kept the review open")
        }

        let agents = try await review("global.agents.notion")
        try expectConfirmation(false, in: agents, "updating agents was allowed without a change")
        try await press("global.agent.codex", in: agents)
        try await apply(agents, server: "notion", enabled: true)
        guard let updated = store.server("notion"), !updated.globalAgents.contains("codex"), updated.globalAgents.count == 3 else {
            throw SceneFailure("the agent selection did not persist")
        }
        let off = try await review("global.switch.notion")
        try await apply(off, server: "notion", enabled: false)
        let on = try await review("global.switch.figma")
        try await apply(on, server: "figma", enabled: true)
    case "window-global-alias":
        try await press("global.name.notion-team", in: window)
        guard store.route == .global("notion"), window.attachedSheet == nil else {
            throw SceneFailure("the alias did not lead to the Global server that manages it")
        }
    case "window-global-unavailable":
        try await press("global.name.sentry", in: window)
        guard store.route == .servers("sentry"), window.attachedSheet == nil else {
            throw SceneFailure("the blocked server did not open its details")
        }
    case "window-global-no-match":
        let controls = globalControls(in: window)
        let total = controls["global.count"]
        let count = total?.accessibilityLabel?() ?? total?.accessibilityTitle?()
        guard !controls.keys.contains(where: { $0.hasPrefix("global.switch.") }), count == "2 servers on globally" else {
            throw SceneFailure("filtering should hide the switches and preserve the Global count. Found \(count ?? "no value"), \(controls.keys.sorted())")
        }
    case "form-global-conflict":
        try expectConfirmation(false, in: window, "a replacement was allowed before approval")
        try await press("global.replace", in: window)
        try expectConfirmation(true, in: window, "replacement consent did not refresh the preview")
        try await press("global.refresh", in: window)
        try expectConfirmation(false, in: window, "refresh retained approval for a previous file list")
    case "form-global-protected":
        try expectConfirmation(false, in: window, "a protected file did not block the change")
        try await press("global.agent.codex", in: window)
        try expectConfirmation(true, in: window, "leaving the blocked agent out did not enable the change")
    case "form-global-limited":
        guard try !control("global.agent.claude", in: window).isAccessibilityEnabled() else {
            throw SceneFailure("a server allowed a restricted agent")
        }
        try await press("global.agent.codex", in: window)
        try expectConfirmation(false, in: window, "a server allowed an empty selection")
        try await press("global.agent.codex", in: window)
        try expectConfirmation(true, in: window, "selecting the only available agent did not reload the preview")
    case "form-global-entry-changed", "form-global-preview-failure", "form-global-new-conflict",
         "form-global-apply-failure", "form-global-stale":
        if scene == "form-global-entry-changed" {
            try await press("global.replace", in: window)
        } else if scene != "form-global-preview-failure" {
            try await press("global.confirm", in: window)
        }
        let recoverable = scene == "form-global-apply-failure" || scene == "form-global-stale"
        try expectConfirmation(recoverable, in: window, "the review did not reflect the latest file state")
        guard globalControls(in: window)["global.feedback"] != nil, store.notices.isEmpty else {
            throw SceneFailure("an unsuccessful change must explain the problem without offering Undo")
        }
    default: break
    }
}
