import AppKit
import MCPScopeCore
import SwiftUI

/// The versions of the parts of MCPScope, and what a person needs who asks for help.
struct VersionsSection: View {
    @Environment(AppStore.self) private var store
    @State private var wasCopied = false

    var body: some View {
        Section("Versions") {
            ForEach(PartVersion.all(in: store.versions.value, app: PartVersion.runningApp, service: store.serviceState,
                                    isLoading: !store.versions.hasEnded)) { part in
                LabeledContent(part.name) { Text(part.version).foregroundStyle(.detail) }.help(part.commit.map { "Build \($0)" } ?? "")
            }
            if let error = store.versions.error {
                Text(error).font(.detail).foregroundStyle(.detail)
            }
            HStack {
                Spacer()
                // The service makes its log on the first start. Until then this opens the folder.
                Button("Show Log in Finder") { if let log = store.serviceLogFile { NSWorkspace.shared.reveal(log) } }
                    .disabled(store.serviceLogFile == nil)
                Button(wasCopied ? "Copied" : "Copy Report") {
                    Clipboard.copy(store.supportReport(app: PartVersion.runningApp))
                    wasCopied = true
                }
                .help("Copies versions, the names of the checks and their results. It has no paths and no keys.")
                .task(id: wasCopied) {
                    guard wasCopied, (try? await Task.sleep(for: .seconds(2))) != nil else { return }
                    wasCopied = false
                }
            }
        }
    }
}
