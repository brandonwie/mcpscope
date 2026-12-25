import AppKit
import MCPScopeCore
import SwiftUI

/// The command `mcpscope` in the Terminal: whether it is there, where it is, and the button to change that.
struct CommandLineToolSettings: View {
    @Environment(AppStore.self) private var store
    @State private var asksToReplace = false

    var body: some View {
        Section("Command Line Tool") {
            if let link = store.cliLink {
                let note = CommandLineToolNote(link)
                FactRow(note.title, note.text, glyph: note.isProblem ? .problem : nil) {
                    LateProgress(isActive: store.isPending(.global(.commandLineTool)))
                    button(note.action, link)
                }
                .confirmationDialog("Replace the command line tool?", isPresented: $asksToReplace) {
                    Button("Replace") { store.setCommandLineTool(installed: true) }
                    Button("Cancel", role: .cancel) {}
                } message: {
                    Text(CommandLineToolNote.replacement(of: link))
                }
            } else {
                Text("Looking for the command…").foregroundStyle(.detail)
            }
            SettingsProblem(item: .global(.commandLineTool))
        }
    }

    @ViewBuilder
    private func button(_ action: CommandLineToolNote.Action, _ link: CLILinkStatus) -> some View {
        switch action {
        case .install: Button("Install") { store.setCommandLineTool(installed: true) }
        case .remove: Button("Remove") { store.setCommandLineTool(installed: false) }
        case .replace: Button("Replace…") { asksToReplace = true }
        case .showFile:
            Button("Show in Finder") { NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: link.linkPath)]) }
        }
    }
}
