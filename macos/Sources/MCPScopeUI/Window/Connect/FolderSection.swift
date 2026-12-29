import SwiftUI

/// The first part of the page: choose a folder or drop one, then see what is in it.
struct FolderSection: View {
    @Environment(AppStore.self) private var store
    let isFirstStart: Bool
    let isDropTarget: Bool
    /// Only a scan that takes longer than a moment shows its progress, and only that hides the last result.
    @State private var isLate = false

    var body: some View {
        Section {
            Group {
                if hasNews { compactArea } else { largeArea }
            }
            .listRowBackground(isDropTarget ? Color.accentColor.opacity(0.18) : nil)
            .task(id: store.scan.isLoading) {
                isLate = false
                guard store.scan.isLoading else { return }
                try? await Task.sleep(for: .milliseconds(600))
                isLate = !Task.isCancelled
            }
            if isLate { progress }
            if let error = store.scan.error, !store.scan.isLoading { failure(error) }
            if let scan, scan.repos.isEmpty { nothing(in: scan) }
        } header: {
            header
        } footer: {
            if !hasNews {
                Text("MCPScope only reads MCP settings files there. It never searches your whole home folder.").detailText()
            }
        }
        // What is open belongs to one folder.
        if let scan, !scan.repos.isEmpty { FoundRepos(scan: scan).id(scan.folder) }
    }

    /// The result that belongs to the page now.
    private var scan: FolderScan? {
        guard !isLate, let scan = store.scan.value else { return nil }
        return store.scan.error != nil && scan.folder != store.scannedFolder ? nil : scan
    }

    private var hasNews: Bool { isLate || scan != nil || store.scan.error != nil && !store.scan.isLoading }

    // MARK: Heading

    @ViewBuilder
    private var header: some View {
        if isFirstStart {
            VStack(alignment: .leading, spacing: 4) {
                Text("Connect your first repository").font(.pageHeadline).foregroundStyle(.primary)
                Text("MCPScope signs in to your MCP servers once and shares them with Claude Code, Codex, Antigravity and OpenCode. "
                    + "Choose a repository, and you see what changes there before anything changes.")
                    .font(.body).foregroundStyle(.detail)
                    .fixedSize(horizontal: false, vertical: true)
            }
            .padding(.bottom, 4)
        } else {
            PartHeading(title: "Connect a Repository", text: "You see what changes there before anything changes.")
        }
    }

    // MARK: Choosing

    private var largeArea: some View {
        VStack(spacing: 6) {
            Image(systemName: "folder.badge.plus")
                .font(.system(size: 34, weight: .light)).foregroundStyle(.secondary).accessibilityHidden(true)
                .padding(.bottom, 2)
            Text("Drop a repository here").font(.system(size: 15, weight: .semibold))
            Text("or a folder that holds several").font(.detail).foregroundStyle(.detail)
            HStack(spacing: Theme.gap) {
                Button("Choose Folder…") { store.chooseFolder() }.buttonStyle(.borderedProminent)
                FolderHints()
            }
            .controlSize(.large)
            .padding(.top, 8)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 18)
    }

    private var compactArea: some View {
        HStack(spacing: Theme.gap) {
            Image(systemName: "folder.badge.plus").foregroundStyle(.secondary).accessibilityHidden(true)
            Text("Drop another repository here").foregroundStyle(.detail)
            Spacer(minLength: Theme.gap)
            FolderHints()
            Button("Choose Folder…") { store.chooseFolder() }
        }
    }

    // MARK: What happened

    private var folderName: String { (store.scannedFolder?.path as NSString?)?.abbreviatingWithTildeInPath ?? "the folder" }

    private var progress: some View {
        HStack(spacing: Theme.gap) {
            ProgressView().controlSize(.small)
            Text("Looking through \(folderName)…")
            Spacer(minLength: Theme.gap)
            Button("Stop") { store.cancelScan() }
        }
    }

    private func failure(_ error: String) -> some View {
        FactRow("MCPScope could not look through \(folderName)", [error, FolderScan.wayToAllow([error])].compactMap { $0 }.joined(separator: "\n"),
                glyph: .problem) {
            // The home folder can only fail again.
            if let folder = store.scannedFolder, !AppStore.isHome(folder) {
                Button("Try Again") { store.scan(folder: folder) }
            }
        }
    }

    @ViewBuilder
    private func nothing(in scan: FolderScan) -> some View {
        let folder = (scan.folder.path as NSString).abbreviatingWithTildeInPath
        if scan.warnings.isEmpty {
            FactRow("No repository with MCP settings in \(folder)", "This folder is not a Git repository itself. If it holds repositories, choose one "
                + "of them: it does not need any MCP settings. In a new project, run \u{201C}git init\u{201D} first.") {}
        } else {
            // There can be a repository in a folder that MCPScope could not read.
            FactRow("MCPScope could not look through all of \(folder)", (scan.warnings + [FolderScan.wayToAllow(scan.warnings)].compactMap { $0 })
                .joined(separator: "\n"), glyph: .problem) { Button("Try Again") { store.scan(folder: scan.folder) } }
        }
    }
}

/// Folders that the user does not have to look for, because an agent has settings for them.
private struct FolderHints: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        let folders = store.folderHints
        if !folders.isEmpty {
            Menu("Folders Your Agents Know") {
                ForEach(folders, id: \.self) { folder in
                    Button((folder as NSString).abbreviatingWithTildeInPath) { store.scan(folder: URL(fileURLWithPath: folder)) }
                }
            }
            .menuStyle(.borderlessButton)
            .foregroundStyle(.brandInk)
            .padding(.horizontal, 10)
            .frame(minHeight: Theme.minHitHeight)
            .background(.brandWash, in: RoundedRectangle(cornerRadius: Theme.controlRadius))
            .fixedSize()
        }
    }
}

/// The heading of a part of the page with one sentence below it.
struct PartHeading: View {
    let title: String
    let text: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(title).font(.sectionTitle).foregroundStyle(.primary).accessibilityAddTraits(.isHeader)
            if let text { Text(text).font(.detail).foregroundStyle(.detail) }
        }
        .fixedSize(horizontal: false, vertical: true)
    }
}
