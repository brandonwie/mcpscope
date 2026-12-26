import AppKit
import SwiftUI

/// Reaches the AppKit table behind a SwiftUI table. Put it into the background of the table.
///
/// SwiftUI lays a new table out at another size first, and AppKit spreads the difference evenly over the columns. Then
/// names get too little room, or the last columns end under the inspector. So this view gives each column its width
/// after each change of the size, until the user drags a column. It also brings the selected row into sight, because a
/// link or another page can select it.
struct TableBridge: NSViewRepresentable {
    struct Column: Equatable {
        /// The whole name. The heading itself can be a shorter form of it.
        let name: String
        let width: CGFloat
    }

    /// A row and its place. SwiftUI selects a row in the AppKit table only while the row is in sight, so the table itself
    /// does not know where to look for it.
    struct Row: Equatable {
        let id: String
        let index: Int
        /// The number of all rows. The table has another one until it knows this row.
        let count: Int
    }

    /// From left to right.
    let columns: [Column]
    /// The room between two columns, when it is not the normal one.
    var spacing: CGFloat?
    var selection: Row?
    /// Learns where the table stands.
    var scroll: TableScroll?
    /// Gets the width of each column by its name after the user has dragged one, and nothing when the table chooses the
    /// widths again.
    var onResize: ([String: CGFloat]) -> Void = { _ in }

    func makeNSView(context: Context) -> TableFinder { TableFinder() }

    func updateNSView(_ view: TableFinder, context: Context) {
        (view.scroll, view.spacing, view.onResize) = (scroll, spacing, onResize)
        guard view.columns != columns || view.selection != selection else { return }
        (view.columns, view.selection) = (columns, selection)
        view.needsLayout = true
    }

    static func dismantleNSView(_ view: TableFinder, coordinator: ()) { view.stop() }
}

/// The view of a `TableBridge`. It finds the table near it.
final class TableFinder: NSView {
    var columns: [TableBridge.Column] = []
    var spacing: CGFloat?
    var selection: TableBridge.Row?
    var scroll: TableScroll?
    var onResize: ([String: CGFloat]) -> Void = { _ in }

    private weak var table: NSTableView?
    private var widths: ColumnWidths?
    /// The ID of the row that has come into sight. The user can scroll away from it again.
    private var shown: String?

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        needsLayout = true
    }

    override func layout() {
        super.layout()
        // The table gets its size in the same pass, perhaps after this view.
        settle(after: 0, attempts: 5)
    }

    override func viewWillStartLiveResize() {
        super.viewWillStartLiveResize()
        widths?.isMoving = true
    }

    override func viewDidEndLiveResize() {
        super.viewDidEndLiveResize()
        widths?.isMoving = false
        needsLayout = true
    }

    func stop() {
        (table, widths) = (nil, nil)
        scroll?.stop()
    }

    private func settle(after seconds: TimeInterval, attempts: Int) {
        DispatchQueue.main.asyncAfter(deadline: .now() + seconds) { [weak self] in
            guard let self, !settle(), attempts > 1 else { return }
            settle(after: 0.05, attempts: attempts - 1)
        }
    }

    /// The result is false while the table does not have its columns or rows yet.
    private func settle() -> Bool {
        if table?.window == nil { follow(find()) }
        guard let table, let view = table.enclosingScrollView else { return true }
        scroll?.follow(view)
        guard table.tableColumns.count == columns.count else { return false }
        widths?.settle(columns, spacing: spacing, in: view.contentView)
        if let selection, shown != selection.id {
            guard table.numberOfRows == selection.count else { return false }
            table.scrollRowToVisible(selection.index)
        }
        shown = selection?.id
        return true
    }

    private func follow(_ table: NSTableView?) {
        stop()
        (self.table, shown) = (table, nil)
        guard let table else { return }
        widths = ColumnWidths(of: table) { [weak self] in self?.needsLayout = true } onUserResize: { [weak self] in self?.onResize($0) }
        widths?.isMoving = inLiveResize
    }

    /// SwiftUI puts the table and its background side by side, a few levels up.
    private func find() -> NSTableView? {
        guard window != nil, !bounds.isEmpty else { return nil }
        let center = convert(NSPoint(x: bounds.midX, y: bounds.midY), to: nil)
        var parent = superview
        while let view = parent {
            if let table = view.tables().first(where: { $0.convert($0.visibleRect, to: nil).contains(center) }) { return table }
            parent = view.superview
        }
        return nil
    }
}

private extension NSView {
    func tables() -> [NSTableView] {
        subviews.flatMap { view in (view as? NSTableView).map { [$0] } ?? view.tables() }
    }
}
