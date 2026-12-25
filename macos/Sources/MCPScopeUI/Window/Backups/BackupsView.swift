import MCPScopeCore
import SwiftUI

/// The backups by day. The selected one shows its files at the right, with Restore and Delete.
struct BackupsView: View {
    @Environment(AppStore.self) private var store
    /// The selection while it has more than one backup. A single one is in the route, so that a link or a
    /// question can open it.
    @State private var several: Set<String> = []

    var body: some View {
        content
            .navigationTitle("Backups")
            .toolbar { ReloadButton(isLoading: store.backups.isLoading) }
            .loadsResults { store.loadBackups() }
            .onChange(of: store.route) { if store.route.name != nil { several = [] } }
    }

    @ViewBuilder
    private var content: some View {
        if let backups = store.backups.value, !backups.isEmpty {
            list(of: backups)
                // Both parts fit beside the sidebar in the smallest window, which is 900 points wide. The window grows
                // when the ideal width does not fit.
                .frame(minWidth: 400)
                // Below a bar across both parts nobody could scroll to the last lines of the list and of the files.
                .showsNotices(of: store)
                .inspector(isPresented: .constant(true)) {
                    BackupDetails(backups: backups.filter { selection.wrappedValue.contains($0.id) })
                        .inspectorColumnWidth(min: 260, ideal: 270, max: 420)
                }
        } else {
            withoutList.showsNotices(of: store)
        }
    }

    @ViewBuilder
    private var withoutList: some View {
        if store.backups.hasEnded {
            // The colours that the system gives these words are too weak in light mode.
            ContentUnavailableView {
                Label {
                    Text(store.backups.error == nil ? "No Backups Yet" : "The Backups Could Not Be Read").foregroundStyle(.primary)
                } icon: {
                    Image(systemName: "clock.arrow.circlepath")
                }
            } description: {
                Text(store.backups.error ?? BackupsView.explanation).foregroundStyle(.detail)
            } actions: {
                if store.backups.error != nil {
                    Button("Try Again") { store.loadBackups() }
                } else if store.isFirstStart {
                    Button("Connect Repository…") { store.chooseFolder() }
                }
            }
        } else {
            LateProgress(isActive: true).frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private static let explanation = "MCPScope makes a backup before it replaces or removes something that you wrote, for example "
        + "when you connect a repository."

    private func list(of backups: [BackupRecord]) -> some View {
        let showsSize = backups.contains { $0.sizeBytes != nil }
        return List(selection: selection) {
            VStack(alignment: .leading, spacing: 6) {
                if let error = store.backups.error {
                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        GlyphView(glyph: .problem)
                        Text("This list can be old, because MCPScope could not read it again: \(error)").textSelection(.enabled)
                    }
                }
                Text(BackupsView.explanation).font(.detail).foregroundStyle(.detail)
            }
            .padding(.vertical, 4)
            .listRowSeparator(.hidden)
            .selectionDisabled()
            ForEach(BackupDay.days(of: backups)) { day in
                Section {
                    ForEach(day.backups) { BackupRow(backup: $0, showsSize: showsSize) }
                } header: {
                    Text(day.title).foregroundStyle(.detail)
                }
            }
        }
        .accessibilityLabel("Backups")
        .contextMenu(forSelectionType: String.self) { ids in
            BackupMenuItems(backups: backups.filter { ids.contains($0.id) })
        }
        .onDeleteCommand { store.askToDelete(backups.filter { selection.wrappedValue.contains($0.id) }) }
    }

    private var selection: Binding<Set<String>> {
        Binding {
            several.isEmpty ? Set([store.route.name].compactMap { $0 }) : several
        } set: { ids in
            several = ids.count > 1 ? ids : []
            store.route = .backups(ids.count == 1 ? ids.first : nil)
        }
    }
}

private struct BackupRow: View {
    @Environment(AppStore.self) private var store
    let backup: BackupRecord
    let showsSize: Bool

    var body: some View {
        HStack(spacing: Theme.gap) {
            // The note is also in the details, so it goes first when the window is small.
            ViewThatFits(in: .horizontal) {
                HStack(spacing: Theme.gap) {
                    title
                    if let note = backup.note { Text(note).foregroundStyle(RowDetail()).lineLimit(1) }
                }
                title
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            if store.isPending(.backup(backup.id)) { LateProgress(isActive: true) }
            column(backup.date.map(DayWords.time), width: 58)
            column(files, width: 48)
            if showsSize { column(backup.sizeBytes?.formatted(.byteCount(style: .file)), width: 52) }
        }
        .padding(.vertical, 2)
        .accessibilityElement(children: .combine)
        .help(backup.changeTitle)
    }

    private var title: some View { Text(backup.changeTitle).lineLimit(1).truncationMode(.middle) }

    private var files: String? {
        let count = backup.configFiles.count
        return count == 0 ? nil : count == 1 ? "1 file" : "\(count) files"
    }

    /// The numbers stand below each other. A longer text, such as the time in another language, is never cut.
    private func column(_ text: String?, width: CGFloat) -> some View {
        Text(text ?? "").monospacedDigit().foregroundStyle(RowDetail()).frame(minWidth: width, alignment: .trailing).fixedSize()
    }
}

/// The second-level words of a row. On the blue of a selected row they need the full strength of the title.
private struct RowDetail: ShapeStyle {
    func resolve(in environment: EnvironmentValues) -> AnyShapeStyle {
        environment.backgroundProminence == .increased ? AnyShapeStyle(Color.primary) : AnyShapeStyle(.detail)
    }
}

/// The menu of the selected rows.
private struct BackupMenuItems: View {
    @Environment(AppStore.self) private var store
    let backups: [BackupRecord]

    var body: some View {
        if let backup = backups.first {
            if backups.count == 1 {
                Button("Restore…") { store.askToRestore(backup) }.disabled(!store.canRestore(backup) || store.isPending(.backup(backup.id)))
            }
            DeleteButton(backups: backups)
            if backups.count == 1 {
                Divider()
                CopyCommandButton(store.command(for: .backup(backup.id)))
            }
        }
    }
}
