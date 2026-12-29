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
func checkGlobalControls(in window: NSWindow, scene: String) async throws {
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
        guard size.width >= 24 && size.height >= 20 else {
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

    switch scene {
    case "window-global":
        for id in ["global.switch.notion", "global.agents.notion"] {
            try await press(id, in: window)
            guard let sheet = window.attachedSheet else { throw SceneFailure("\(id) did not open a review") }
            if id == "global.agents.notion" { try await press("global.agent.codex", in: sheet) }
            guard try control("global.confirm", in: sheet).isAccessibilityEnabled() else {
                throw SceneFailure("a valid review did not enable its action")
            }
            try await press("global.cancel", in: sheet)
            guard window.attachedSheet == nil else { throw SceneFailure("Cancel kept the Global review open") }
        }
    case "form-global-conflict":
        guard try !control("global.confirm", in: window).isAccessibilityEnabled() else {
            throw SceneFailure("a replacement was allowed before approval")
        }
        try await press("global.replace", in: window)
        guard try control("global.confirm", in: window).isAccessibilityEnabled() else {
            throw SceneFailure("replacement consent did not refresh the preview")
        }
        try await press("global.refresh", in: window)
        guard try !control("global.confirm", in: window).isAccessibilityEnabled() else {
            throw SceneFailure("refresh retained approval for a previous file list")
        }
    case "form-global-protected":
        guard try !control("global.confirm", in: window).isAccessibilityEnabled() else {
            throw SceneFailure("a protected file did not block the change")
        }
        try await press("global.agent.codex", in: window)
        guard try control("global.confirm", in: window).isAccessibilityEnabled() else {
            throw SceneFailure("leaving the blocked agent out did not enable the change")
        }
    default: break
    }
}
