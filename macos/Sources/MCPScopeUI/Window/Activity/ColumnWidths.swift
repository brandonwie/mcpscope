import AppKit

/// Keeps the widths of the columns of one AppKit table, until the user drags a column. Then the columns only share
/// what a new size of the table gives or takes.
@MainActor
final class ColumnWidths {
    private let table: NSTableView
    /// AppKit has changed a width, and nobody has asked for that.
    private let onOtherResize: () -> Void
    private let onUserResize: ([String: CGFloat]) -> Void

    /// The columns that have their widths, what the widths are, and the room that there was.
    private var columns: [TableBridge.Column] = []
    private var widths: [CGFloat] = []
    private var room: CGFloat = 0
    /// How often these columns got the same widths again.
    private var attempts = 0
    private var isUserSized = false
    private var isResizing = false
    /// SwiftUI switches off the notifications of its table, so the columns themselves have to tell a change.
    private var watched: [NSTableColumn] = []
    private var watches: [NSKeyValueObservation] = []
    private let style: NSTableView.ColumnAutoresizingStyle

    init(of table: NSTableView, onOtherResize: @escaping () -> Void, onUserResize: @escaping ([String: CGFloat]) -> Void) {
        (self.table, self.onOtherResize, self.onUserResize, style) = (table, onOtherResize, onUserResize, table.columnAutoresizingStyle)
    }

    /// The size of the table changes step by step. AppKit would spread the widths that the columns had before the first
    /// step. A column that is new since then had none, and its width would be no number.
    var isMoving = false {
        didSet { table.columnAutoresizingStyle = isMoving ? .noColumnAutoresizing : style }
    }

    func settle(_ columns: [TableBridge.Column], spacing: CGFloat?, in clip: NSClipView) {
        watch(table.tableColumns)
        if isUserSized, self.columns.map(\.name) != columns.map(\.name) {
            isUserSized = false
            onUserResize([:])
        }
        let current = table.tableColumns.map(\.width)
        let room = clip.bounds.width - clip.contentInsets.left - clip.contentInsets.right
        let isNew = self.room != room || !isUserSized && self.columns != columns
        guard isNew || !isUserSized && widths != current else { return attempts = 0 }
        // Another system could answer each change with one of its own, and that would never end.
        attempts = isNew ? 1 : attempts + 1
        guard attempts <= 5 else { return }
        (self.columns, self.room) = (columns, room)
        if let spacing { table.intercellSpacing.width = spacing }
        resize(to: isUserSized ? current : columns.map(\.width))
        for (column, wanted) in zip(table.tableColumns, columns) {
            column.headerToolTip = wanted.name
            column.headerCell.setAccessibilityLabel(wanted.name)
        }
    }

    private func resize(to wanted: [CGFloat]) {
        isResizing = true
        // Else AppKit answers each new width with other widths for the columns before it.
        table.columnAutoresizingStyle = .noColumnAutoresizing
        for (column, width) in zip(table.tableColumns, wanted) { column.width = width }
        fill()
        // With a scroll bar that is always there, the table can keep the width that it had before the columns.
        table.tile()
        (table.columnAutoresizingStyle, isResizing) = (isMoving ? .noColumnAutoresizing : style, false)
        widths = table.tableColumns.map(\.width)
        // Rows that move while the columns change keep the width that the table had for a moment.
        table.enumerateAvailableRowViews { [table] row, _ in row.setFrameSize(NSSize(width: table.bounds.width, height: row.frame.height)) }
        if isUserSized { tellUserWidths() }
    }

    /// All columns share the room that is left, or give what is too much. `sizeToFit` of AppKit cannot do that while the
    /// table is moving.
    private func fill() {
        let all = table.tableColumns
        guard let last = all.last else { return }
        var rest = room - table.rect(ofColumn: all.count - 1).maxX - table.rect(ofColumn: 0).minX
        // Some columns reach their least width first, and then the others have to give more.
        for _ in all {
            let open = all.filter { rest > 0 ? $0.width < $0.maxWidth : $0.width > $0.minWidth }
            guard !open.isEmpty else { return }
            let each = (rest / CGFloat(open.count)).rounded(.down)
            guard each != 0 else { break }
            for column in open {
                let old = column.width
                column.width = min(max(old + each, column.minWidth), column.maxWidth)
                rest -= column.width - old
            }
        }
        if rest > 0 { last.width += rest }
    }

    private func watch(_ columns: [NSTableColumn]) {
        guard columns != watched else { return }
        watched = columns
        watches = columns.map { column in
            column.observe(\.width) { [weak self] _, _ in MainActor.assumeIsolated { self?.columnDidResize() } }
        }
    }

    private func columnDidResize() {
        guard !isResizing, table.tableColumns.count == columns.count else { return }
        if let header = table.headerView, header.resizedColumn >= 0 { isUserSized = true }
        if isUserSized { tellUserWidths() } else { onOtherResize() }
    }

    private func tellUserWidths() {
        onUserResize(Dictionary(zip(columns.map(\.name), table.tableColumns.map(\.width))) { first, _ in first })
    }
}
