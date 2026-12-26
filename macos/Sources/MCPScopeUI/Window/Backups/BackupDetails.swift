import MCPScopeCore
import SwiftUI

/// What the selected backups hold, and what the user can do with them.
struct BackupDetails: View {
    let backups: [BackupRecord]

    var body: some View {
        if backups.count == 1 {
            OneBackup(backup: backups[0])
        } else if backups.isEmpty {
            NoSelection("Select a backup to see its files.")
        } else {
            VStack(spacing: 12) {
                Text("\(backups.count) backups selected").font(.headline)
                DeleteButton(backups: backups)
            }
            .padding(Theme.pageEdge)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }
}

private struct OneBackup: View {
    @Environment(AppStore.self) private var store
    let backup: BackupRecord

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                VStack(alignment: .leading, spacing: 3) {
                    Text(backup.changeTitle).font(.system(size: 15, weight: .semibold)).accessibilityAddTraits(.isHeader)
                    Text(backup.date?.formatted(date: .long, time: .shortened) ?? "Unknown date").font(.detail).foregroundStyle(.detail)
                    if let date = backup.restoredDate, backup.outcome == .finished {
                        Text("\(backup.restoredWord) \(date.formatted(date: .long, time: .shortened))").font(.detail).foregroundStyle(.detail)
                    }
                }
                if let warning = backup.onlyCopyWarning {
                    Text(warning).textSelection(.enabled)
                }
                HStack {
                    if store.canRestore(backup) {
                        Button("Restore…") { store.askToRestore(backup) }
                            .disabled(store.isPending(.backup(backup.id)) || store.settingsObstacle != nil).help(store.settingsObstacle ?? "")
                    }
                    DeleteButton(backups: [backup])
                    LateProgress(isActive: store.isPending(.backup(backup.id)))
                }
                Text(backup.explanation(canRestore: store.canRestore(backup))).font(.detail).foregroundStyle(.detail)
                Divider()
                if backup.files.isEmpty {
                    let hasSettings = backup.items.contains { $0.kind == "manifest" }
                    Text(hasSettings ? "It holds the settings of MCPScope from before the change, and no config file of an agent."
                        : "It holds no config file of an agent.")
                        .font(.detail).foregroundStyle(.detail)
                }
                FileList(files: backup.files)
            }
            .fixedSize(horizontal: false, vertical: true)
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }
}

struct DeleteButton: View {
    @Environment(AppStore.self) private var store
    let backups: [BackupRecord]

    var body: some View {
        Button("Delete…") { store.askToDelete(backups) }.disabled(backups.contains { store.isPending(.backup($0.id)) })
    }
}

/// The config files below their folders. A repository with worktrees has the same files several times.
private struct FileList: View {
    let files: [BackedUpFile]

    var body: some View {
        ForEach(groups, id: \.title) { group in
            VStack(alignment: .leading, spacing: 8) {
                Text(group.title).font(.headline).lineLimit(2).truncationMode(.middle).help(group.title)
                    .accessibilityAddTraits(.isHeader)
                ForEach(group.files) { file in
                    VStack(alignment: .leading, spacing: 1) {
                        // A path breaks after a slash, so the second line often is the name of the file.
                        Text(file.name).lineLimit(2).truncationMode(.middle)
                        Text(words(for: file)).font(.detail).foregroundStyle(.detail)
                        if !file.lostServers.isEmpty {
                            Text("Your \(file.lostServers.count == 1 ? "server" : "servers"): \(file.lostServers.inWords)").font(.detail).foregroundStyle(.detail)
                        }
                    }
                    .accessibilityElement(children: .combine)
                    .help(file.path)
                    .contextMenu { FolderMenuItems(path: file.path) }
                }
            }
        }
    }

    /// In the order of the backup, which starts with the repository itself.
    private var groups: [(title: String, files: [BackedUpFile])] {
        var order: [String] = []
        let byGroup = Dictionary(grouping: files, by: \.group)
        for file in files where !order.contains(file.group) { order.append(file.group) }
        return order.map { ($0, byGroup[$0] ?? []) }
    }

    private func words(for file: BackedUpFile) -> String {
        [file.agent, file.wasNew ? "was not there before" : nil].compactMap { $0 }.joined(separator: ", ")
    }
}
