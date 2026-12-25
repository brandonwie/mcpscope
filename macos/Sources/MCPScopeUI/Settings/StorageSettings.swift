import AppKit
import MCPScopeCore
import SwiftUI

/// Where MCPScope keeps its files, and which versions run.
struct StorageSettings: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        Section("Storage") {
            if let folder = store.snapshot?.homeDir, !folder.isEmpty {
                FactRow("Data folder", (folder as NSString).abbreviatingWithTildeInPath) {
                    Button("Show in Finder") { NSWorkspace.shared.selectFile(nil, inFileViewerRootedAtPath: folder) }
                }
            }
            versions
        }
        // Another service can have another version.
        .task(id: store.snapshot?.instanceID) { store.loadVersions() }
    }

    @ViewBuilder
    private var versions: some View {
        if let versions = store.versions.value {
            let note = VersionNote(versions, app: Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String,
                                   service: store.serviceState, system: ProcessInfo.processInfo.operatingSystemVersionString)
            FactRow("Versions", note.line) { Button("Copy") { Clipboard.copy(note.report) } }
        } else if let error = store.versions.error {
            FactRow("MCPScope could not read its versions", error, glyph: .problem) { Button("Try Again") { store.loadVersions() } }
        } else {
            FactRow("Versions", "Reading the versions…") { LateProgress(isActive: true) }
        }
    }
}
