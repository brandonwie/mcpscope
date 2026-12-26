import MCPScopeCore
import SwiftUI

/// Where the server is, and what it offers.
struct ServerConnection: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow

    var body: some View {
        PageSection("Connection") {
            VStack(alignment: .leading, spacing: 8) {
                Fact("Type") { Text(store.kind(of: server)) }
                if server.isRemote {
                    if let url = server.url, !url.isEmpty { Fact("Address", copies: url) { Text(url.shortAddress).lineLimit(4) } }
                } else {
                    // "Copy Command" in the menus copies a command of MCPScope.
                    Fact("Command", copies: server.commandPreview, as: "Start Command") {
                        Text(server.commandPreview.isEmpty ? "Not known" : server.commandPreview)
                            .font(.system(size: 12, design: .monospaced))
                            .lineLimit(6)
                    }
                    if !server.envNames.isEmpty { Fact("Environment") { Text(server.envNames.inWords) } }
                    if server.allowDaemonStdio == true { Fact("Permission") { Text("MCPScope may run the command") } }
                }
                if let tools { Fact("Tools") { Text(tools) } }
                if let error = server.lastError, !error.isEmpty, !isExplainedAbove {
                    Fact("Last error") { ErrorText(error) }
                }
            }
        }
    }

    private var tools: String? {
        guard let count = server.toolCount, count > 0 else { return server.isDaemonProxied ? "Not known yet" : nil }
        guard let readOnly = server.readOnlyToolCount, readOnly > 0 else { return "\(count)" }
        return count == 1 ? "1, read only" : "\(count), \(readOnly == count ? "all" : "\(readOnly)") of them read only"
    }

    /// The first lines of the inspector show the error when it is the reason for a problem. Else it is old or harmless.
    private var isExplainedAbove: Bool {
        store.attention.contains { $0.isTrouble(of: server.name) }
    }
}

/// A name with its value, and with a button that copies the value.
private struct Fact<Value: View>: View {
    let name: String
    let copy: String?
    let nameOfCopy: String
    @ViewBuilder let value: Value

    init(_ name: String, copies copy: String? = nil, as nameOfCopy: String? = nil, @ViewBuilder value: () -> Value) {
        self.name = name
        self.copy = copy
        self.nameOfCopy = nameOfCopy ?? name
        self.value = value()
    }

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
            Text(name).foregroundStyle(.detail).frame(width: 82, alignment: .leading)
            value.textSelection(.enabled).fixedSize(horizontal: false, vertical: true)
            if let copy, !copy.isEmpty {
                Button("Copy \(nameOfCopy)", systemImage: "doc.on.doc") { Clipboard.copy(copy) }
                    .labelStyle(.iconOnly)
                    .buttonStyle(.borderless)
                    .help("Copy \(nameOfCopy)")
            }
        }
        .accessibilityElement(children: .contain)
    }
}

extension String {
    /// Nearly every address starts with https, so the start tells nothing. Another one is a warning.
    var shortAddress: String { hasPrefix("https://") ? String(dropFirst(8)) : self }
}
