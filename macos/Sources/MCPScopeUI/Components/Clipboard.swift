import AppKit
import MCPScopeCore
import SwiftUI

enum Clipboard {
    static func copy(_ text: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
    }
}

/// Copies the command that does the same in the terminal. It teaches the command line tool, and it shows
/// that the app does nothing special.
struct CopyCommandButton: View {
    let command: String?

    init(_ command: String?) { self.command = command }

    var body: some View {
        if let command, !command.isEmpty {
            Button {
                Clipboard.copy(command)
            } label: {
                Label("Copy Command", systemImage: "doc.on.doc")
            }
            .help(command)
        }
    }
}

/// The items that every folder has in its context menu.
struct FolderMenuItems: View {
    let path: String

    var body: some View {
        Button {
            NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: path)])
        } label: {
            Label("Show in Finder", systemImage: "folder")
        }
        Button {
            Clipboard.copy(path)
        } label: {
            Label("Copy Path", systemImage: "doc.on.doc")
        }
    }
}

extension RepoRow {
    /// The path of the folder for people, with `~` for the home folder.
    var shortPath: String { (fullPath as NSString).abbreviatingWithTildeInPath }
    /// The path of the folder for other programs.
    var fullPath: String {
        absPath ?? path.replacingOccurrences(of: "$HOME", with: NSHomeDirectory())
    }
}
