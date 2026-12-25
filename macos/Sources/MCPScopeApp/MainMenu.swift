import AppKit
import MCPScopeCore
import MCPScopeUI

/// The main menu. It exists from the start, also while the app has no Dock icon and the menu does not show:
/// without it, the shortcuts for copy, paste and undo would do nothing in the panel.
@MainActor
final class MainMenu: NSObject, NSMenuItemValidation {
    private let store: AppStore
    private let host: any AppHost
    private let typing = TypingWatch()

    init(store: AppStore, host: any AppHost) {
        self.store = store
        self.host = host
    }

    func install() {
        let window = windowMenu(), help = helpMenu(), bar = NSMenu()
        for menu in [appMenu(), fileMenu(), editMenu(), viewMenu(), window, help] {
            let item = NSMenuItem()
            item.submenu = menu
            bar.addItem(item)
        }
        NSApp.mainMenu = bar
        // macOS adds the open windows to the one and a search field to the other.
        NSApp.windowsMenu = window
        NSApp.helpMenu = help
    }

    // MARK: - The menus

    private func appMenu() -> NSMenu {
        menu("MCPScope", [
            item("About MCPScope", #selector(NSApplication.orderFrontStandardAboutPanel(_:))),
            .separator(),
            own("Settings…", #selector(openSettings), ","),
            .separator(),
            item("Hide MCPScope", #selector(NSApplication.hide(_:)), "h"),
            item("Hide Others", #selector(NSApplication.hideOtherApplications(_:)), "h", [.command, .option]),
            item("Show All", #selector(NSApplication.unhideAllApplications(_:))),
            .separator(),
            own("Quit MCPScope", #selector(quit), "q"),
        ])
    }

    private func fileMenu() -> NSMenu {
        menu("File", [
            own("Connect Repository…", #selector(connectRepository), "o"),
            .separator(),
            item("Close", #selector(NSWindow.performClose(_:)), "w"),
        ])
    }

    private func editMenu() -> NSMenu {
        menu("Edit", [
            own("Undo", #selector(undoLast), "z"),
            item("Redo", Selector(("redo:")), "z", [.command, .shift]),
            .separator(),
            item("Cut", #selector(NSText.cut(_:)), "x"),
            item("Copy", #selector(NSText.copy(_:)), "c"),
            item("Paste", #selector(NSText.paste(_:)), "v"),
            item("Select All", #selector(NSText.selectAll(_:)), "a"),
            .separator(),
            own("Find", #selector(find), "f"),
        ])
    }

    private func viewMenu() -> NSMenu {
        let sections = Route.Section.sidebar.enumerated().map { index, section in
            let item = own(section.title, #selector(showSection(_:)), String(index + 1))
            item.representedObject = section
            return item
        }
        return menu("View", sections + [
            .separator(),
            own("Refresh", #selector(refresh), "r"),
            .separator(),
            item("Show Sidebar", #selector(NSSplitViewController.toggleSidebar(_:)), "s", [.command, .control]),
            item("Enter Full Screen", #selector(NSWindow.toggleFullScreen(_:)), "f", [.command, .control]),
        ])
    }

    private func windowMenu() -> NSMenu {
        menu("Window", [
            item("Minimize", #selector(NSWindow.performMiniaturize(_:)), "m"),
            item("Zoom", #selector(NSWindow.performZoom(_:))),
            .separator(),
            own("MCPScope", #selector(openWindow), "0"),
            .separator(),
            item("Bring All to Front", #selector(NSApplication.arrangeInFront(_:))),
        ])
    }

    private func helpMenu() -> NSMenu {
        menu("Help", [
            own("MCPScope Help", #selector(openHelp), "?"),
            own("Report an Issue", #selector(reportIssue)),
        ])
    }

    private func menu(_ title: String, _ items: [NSMenuItem]) -> NSMenu {
        let menu = NSMenu(title: title)
        items.forEach(menu.addItem)
        return menu
    }

    /// An item for the window or the view that has the keyboard. macOS knows most of these actions.
    private func item(_ title: String, _ action: Selector, _ key: String = "",
                      _ modifiers: NSEvent.ModifierFlags = .command) -> NSMenuItem {
        let item = NSMenuItem(title: title, action: action, keyEquivalent: key)
        item.keyEquivalentModifierMask = modifiers
        return item
    }

    /// An item for this object.
    private func own(_ title: String, _ action: Selector, _ key: String = "") -> NSMenuItem {
        let item = item(title, action, key)
        item.target = self
        return item
    }

    // MARK: - The actions

    @objc private func openSettings() { host.openSettings() }
    @objc private func openWindow() { host.openWindow() }
    @objc private func quit() { host.quit() }
    @objc private func refresh() { store.refresh() }
    @objc private func connectRepository() { store.chooseFolder() }
    @objc private func openHelp() { open("https://github.com/brandonwie/mcpscope#readme") }
    @objc private func reportIssue() { open("https://github.com/brandonwie/mcpscope/issues/new") }

    private func open(_ page: String) {
        if let page = URL(string: page) { host.open(page) }
    }

    @objc private func showSection(_ item: NSMenuItem) {
        guard let section = item.representedObject as? Route.Section else { return }
        // An open form stays as it is. The panel and the settings can still bring it to the front in this way.
        if !host.hasOpenSheet { store.section = section }
        host.openWindow()
    }

    @objc private func undoLast() { undo?.action() }

    /// What Undo does now, and what the menu says about it. Nil when there is nothing to take back.
    private var undo: (title: String, help: String?, action: () -> Void)? {
        let field = typing.undoable
        switch store.undoStep(text: field?.text, showsSwitches: showsSwitches) {
        case .typing?: return field.map { ($0.undoManager.undoMenuItemTitle, nil, $0.undoManager.undo) }
        case .lastSwitch?: return ("Undo Last Switch", store.lastSwitch?.text, store.undoLastSwitch)
        case nil: return nil
        }
    }

    @objc private func find() {
        guard let window = NSApp.keyWindow else { return }
        if let item = searchItem(in: window) {
            item.beginSearchInteraction()
        } else if let field = searchField(in: window) {
            window.makeFirstResponder(field)
        }
    }

    private func searchItem(in window: NSWindow) -> NSSearchToolbarItem? {
        window.toolbar?.items.lazy.compactMap { $0 as? NSSearchToolbarItem }.first
    }

    /// The pages are SwiftUI, so nothing but the view tree knows their search field.
    private func searchField(in window: NSWindow) -> NSSearchField? {
        func search(_ view: NSView) -> NSSearchField? {
            (view as? NSSearchField) ?? view.subviews.lazy.compactMap(search).first
        }
        return window.contentView.flatMap(search)
    }

    // MARK: - What is possible now

    /// A form or a question has the keyboard. The page behind it must not change.
    private var isInForm: Bool { NSApp.keyWindow?.isSheet == true }

    /// Not the settings, nor any form or question.
    private var showsSwitches: Bool { [.panel, .window].contains(NSApp.keyWindow?.surface) }

    func validateMenuItem(_ item: NSMenuItem) -> Bool {
        switch item.action {
        case #selector(undoLast):
            let undo = undo
            item.title = undo?.title ?? "Undo"
            item.toolTip = undo?.help
            return undo != nil
        case #selector(find):
            return NSApp.keyWindow.map { searchItem(in: $0) != nil || searchField(in: $0) != nil } ?? false
        case #selector(showSection(_:)):
            item.state = item.representedObject as? Route.Section == store.section ? .on : .off
            return !isInForm
        case #selector(connectRepository):
            return !isInForm
        default:
            return true
        }
    }
}
