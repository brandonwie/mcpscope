import AppKit
import MCPScopeUI

struct SceneFailure: Error, CustomStringConvertible {
    let description: String
    init(_ description: String) { self.description = description }
}

/// While somebody reads, the new requests wait above the list. A selection
/// or a scroll offset alone is no proof that the old row is still there.
@MainActor
func refreshActivity(in window: NSWindow, store: AppStore, selecting: Bool) async throws {
    let row = selecting ? 1 : 34, original = store.activity.events.map(\.id)
    guard let table = window.table, table.numberOfRows == original.count, original.indices.contains(row) else {
        throw SceneFailure("the requests did not load")
    }
    if selecting { table.selectRowIndexes([row], byExtendingSelection: false) } else { table.scrollRowToVisible(row) }
    try await Task.sleep(for: .milliseconds(300))
    let offset = table.visibleRect.minY
    guard let anchor = table.rowView(atRow: row, makeIfNecessary: false) else {
        throw SceneFailure("the request never came into view")
    }
    await store.loadActivity().value
    try await Task.sleep(for: .milliseconds(300))
    let current = store.activity.events.map(\.id)
    guard current.count == original.count + 5, current.suffix(original.count).elementsEqual(original),
          current[row] != original[row] else { throw SceneFailure("the refresh did not add five new requests at the top") }
    guard table.numberOfRows == original.count, table.row(for: anchor) == row,
          abs(table.visibleRect.minY - offset) < 1, !selecting || table.selectedRow == row else {
        throw SceneFailure("the visible request moved during the refresh")
    }
}

/// Check controls after SwiftUI has mounted the scene and its scripted action has run.
/// A successful screenshot by itself cannot tell us whether the requested state appeared.
@MainActor
func sceneProblem(_ window: NSWindow, scene: String, store: AppStore) -> String? {
    guard let view = window.contentView else { return "missing content view" }
    view.layoutSubtreeIfNeeded()
    guard !view.bounds.isEmpty, view.bounds.width.isFinite, view.bounds.height.isFinite else {
        return "invalid content bounds \(view.bounds)"
    }
    switch scene {
    case "window-global", "window-global-many":
        guard store.section == .global, store.globalCatalogServers.first?.isGlobal == true,
              store.globalCatalogServers.contains(where: { !$0.isGlobal }) else {
            return "Global must show active and available servers"
        }
    case "window-global-first", "panel-global-first", "window-global-details":
        guard !store.isFirstStart, store.server("notion")?.isGlobal == true,
              store.repos.isEmpty, store.serversToPause.contains(where: { $0.name == "notion" }) else {
            return "a Global setup needs no project"
        }
    case "window-global-partial":
        guard let repo = store.repo("web-app"), let row = repo.servers.first(where: { $0.name == "notion" }),
              row.partialGlobalBy == "notion", row.savedEnabled == false, !row.enabled else {
            return "Global for one agent changed another agent’s saved choice"
        }
    case "window-global-repository":
        guard let repo = store.repo("web-app"), let row = repo.servers.first(where: { $0.name == "notion" }),
              store.isCoveredByGlobal(row, in: repo), !store.hasSwitch(row, in: repo) else {
            return "a Global server must link to Global in the repository"
        }
    case "window-servers", "window-servers-none-selected", "window-servers-many", "window-servers-one-repository",
         "window-servers-local", "window-servers-found", "window-servers-error",
         "window-servers-tested", "window-servers-details-toggled", "window-servers-read-only":
        guard let table = window.table else { return "server table is missing" }
        var query = ServerQuery()
        if scene == "window-servers-found" { query.search = "web-app no" }
        let count = store.serverRows.filter(query.matches).count
        guard count > 0, table.numberOfRows == count else { return "expected \(count) servers, found \(table.numberOfRows)" }
        let visible = table.tableColumns.filter { !$0.isHidden }
        guard visible.count >= 3, visible.allSatisfy({ $0.width > 0 && $0.width.isFinite && $0.headerToolTip?.isEmpty == false }) else {
            return "a visible column has no width or full header"
        }
        if scene == "window-servers-error", store.serverRows.first(where: { $0.name == "figma" })?.state?.word != "Not working" {
            return "the last failed request was lost"
        }
        if scene == "window-servers-tested" {
            guard let server = store.server("sentry"), store.failedTests(of: server) == ["api-server"],
                  store.serverRows.first(where: { $0.name == "sentry" })?.state?.word == "Test failed",
                  store.testResult(of: "sentry", in: "web-app")?.success != nil else {
                return "the successful test hid a failure in another repository"
            }
        }
        if scene == "window-servers-read-only" {
            guard let row = store.serverRows.first(where: { $0.name == "linear" }), row.state?.word == "Signed out",
                  !row.needsAttention else { return "an inactive account raised a connection alarm" }
        }
        if scene == "window-servers-details-toggled", store.preferences.showsInspector {
            return "the inspector should be closed"
        }
    case "window-activity-scrolled":
        guard let table = window.table, table.visibleRect.minY > 0 else { return "the refresh lost the scroll position" }
    case "window-backups-several":
        guard window.longestTable?.numberOfSelectedRows == 3 else { return "expected three selected backups" }
    case "window-servers-question-again", "window-repository-test-again", "window-repository-command-again":
        guard let question = store.confirmation, question.hasNews, question.id == store.drawnQuestion, window.attachedSheet != nil else {
            return "a changed request needs a new confirmation"
        }
        if scene == "window-repository-command-again", question.command?.contains("--browser=firefox") != true {
            return "the new question did not show the changed command"
        }
    default: break
    }
    return nil
}

/// Perform the action in the mounted table. No event is posted to the system.
@MainActor
func checkServerActions(in window: NSWindow, scene: String, store: AppStore) async throws {
    guard let table = window.table else { throw SceneFailure("missing server table") }
    let rows = ServerListing().rows(of: store.serverRows, for: ServerQuery())
    if scene == "window-servers-none-selected" {
        guard table.selectedRow == -1, let first = rows.first else { throw SceneFailure("expected no selected server") }
        table.selectRowIndexes([0], byExtendingSelection: false)
        try await Task.sleep(for: .milliseconds(250))
        guard store.route == .servers(first.name) else { throw SceneFailure("selecting a row did not open its details") }
        table.deselectAll(nil)
        try await Task.sleep(for: .milliseconds(250))
        guard store.route == .servers() else { throw SceneFailure("deselecting the server kept its details") }
        return
    }
    guard let row = rows.firstIndex(where: { $0.name == "notion" }), table.selectedRow == row else {
        throw SceneFailure("the inspector and the table disagree about the selected server")
    }
    let rect = table.rect(ofRow: row)
    let point = table.convert(NSPoint(x: rect.midX, y: rect.midY), to: nil)
    guard let event = NSEvent.mouseEvent(with: .rightMouseDown, location: point, modifierFlags: [], timestamp: 0,
                                        windowNumber: window.windowNumber, context: nil, eventNumber: 0, clickCount: 1, pressure: 1),
          let menu = table.menu(for: event) else { throw SceneFailure("missing context menu for the server") }
    menu.update()
    let titles = menu.items.map(\.title)
    guard titles.contains("Test"), titles.contains("Clear Cache"), titles.contains("Remove Server…"),
          let pause = titles.firstIndex(of: "Test the Pause…") else {
        throw SceneFailure("missing actions for a server in one repository: \(titles)")
    }
    menu.performActionForItem(at: pause)
    try await Task.sleep(for: .milliseconds(250))
    guard let question = store.confirmation, question.message.contains("notion") || question.title.contains("notion"),
          window.attachedSheet != nil else { throw SceneFailure("the pause test did not ask about the selected server") }
    store.cancelConfirmation()
}
