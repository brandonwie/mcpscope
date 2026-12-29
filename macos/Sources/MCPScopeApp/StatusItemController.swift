import AppKit
import MCPScopeUI

/// The menu bar icon with its panel, and with a small menu for a right click or Control-click.
@MainActor
final class StatusItemController: NSObject {
    private let store: AppStore
    private let host: any AppHost
    private let panel: PanelController

    init(store: AppStore, host: any AppHost, activator: WindowActivator) {
        self.store = store
        self.host = host
        panel = PanelController(name: "MCPScope", autosaveName: "MCPScope", width: Theme.panelWidth, maxHeight: Theme.panelMaxHeight) {
            PanelRootView(store: store)
        }
        super.init()
        panel.onOpen = { store.surfaceAppeared(.panel) }
        panel.onClose = { store.surfaceDisappeared(.panel) }
        panel.onQuestion = { activator.takeFocus(for: $0) }
        panel.secondaryMenu = { [unowned self] in smallMenu() }
        follow { [weak self] in self?.showState() }
    }

    func closePanel() {
        panel.close()
    }

    private func showState() {
        let state = store.menuBarState, item = panel.statusItem
        item.isVisible = store.preferences.showsMenuBarIcon
        item.button?.image = StatusGlyph(state.shape).image
        item.button?.toolTip = state.lines.joined(separator: "\n")
        item.button?.setAccessibilityLabel(state.lines.joined(separator: ", "))
    }

    // MARK: - The small menu

    private func smallMenu() -> NSMenu {
        let menu = NSMenu()
        for (title, action, key) in [("Open MCPScope", #selector(openWindow), "0"),
                                     ("Global Servers", #selector(openGlobal), ""),
                                     ("Settings…", #selector(openSettings), ","),
                                     ("Quit MCPScope", #selector(quit), "q")] {
            if action == #selector(quit) { menu.addItem(.separator()) }
            menu.addItem(withTitle: title, action: action, keyEquivalent: key).target = self
        }
        return menu
    }

    @objc private func openWindow() { host.openWindow() }
    @objc private func openGlobal() { store.show(.global()) }
    @objc private func openSettings() { host.openSettings() }
    @objc private func quit() { host.quit() }
}

private extension StatusGlyph {
    init(_ shape: MenuBarState.Shape) {
        switch shape {
        case .running: self = .running
        case .needsUser: self = .needsUser
        case .stopped: self = .stopped
        }
    }
}

/// Runs `work` now, and again after each change of the observable values that it reads.
@MainActor
private func follow(_ work: @escaping @MainActor () -> Void) {
    withObservationTracking(work) {
        // This is called just before the change.
        Task { @MainActor in follow(work) }
    }
}
