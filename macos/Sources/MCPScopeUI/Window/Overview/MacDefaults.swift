import MCPScopeCore
import SwiftUI

/// A computer default and a pause are independent. The latter never changes a grant.
struct MacDefaults: View {
    @Environment(AppStore.self) private var store
    @State private var filter = ""

    var body: some View {
        let servers = store.servers.filter { $0.defaultEnabled != nil }
        let term = filter.trimmingCharacters(in: .whitespacesAndNewlines)
        let visible = term.isEmpty ? servers : servers.filter { $0.name.localizedCaseInsensitiveContains(term) }
        PageSection("Defaults on This Mac") {
            Text("New and connected repositories use these settings unless you override a switch in a repository.")
                .font(.callout).foregroundStyle(.secondary).fixedSize(horizontal: false, vertical: true)
            if servers.count > 8 || !filter.isEmpty {
                TextField("Find a server", text: $filter)
                    .textFieldStyle(.roundedBorder).frame(maxWidth: 300)
            }
            VStack(spacing: 0) {
                ForEach(visible) { server in
                    if server.id != visible.first?.id { Divider() }
                    MacDefaultRow(server: server)
                }
                if visible.isEmpty {
                    Text("No matching servers").foregroundStyle(.secondary).padding(.vertical, 10)
                }
            }
            .padding(.horizontal, 12)
            .background(.quaternary.opacity(0.55), in: RoundedRectangle(cornerRadius: 10))
        } aside: {
            Button("Manage Servers") { store.section = .servers }.buttonStyle(.link)
        }
    }
}

private struct MacDefaultRow: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow

    var body: some View {
        let enabled = Binding(get: { server.defaultEnabled == true }, set: { store.setDefault(server.name, on: $0) })
        let overrides = store.repos.filter { repo in
            repo.canInherit(server) && repo.servers.contains { $0.name == server.name && $0.inherited != true }
        }
        HStack(spacing: 12) {
            Button { store.show(.servers(server.name)) } label: {
                Text(server.name).lineLimit(1).truncationMode(.middle)
            }
            .buttonStyle(.plain).help("Show \(server.name) and its repositories")
            if let state = store.state(of: server) {
                Text(state.shortWord).font(.detail).foregroundStyle(.detail)
            }
            Spacer(minLength: 4)
            if !overrides.isEmpty {
                Menu {
                    ForEach(overrides) { repo in
                        Button(repo.slug) { store.show(.repos(repo.slug)) }
                    }
                } label: {
                    RowMenuLabel(title: overrides.count == 1 ? "1 override" : "\(overrides.count) overrides", symbol: "chevron.down")
                        .font(.detail).foregroundStyle(.secondary)
                }
                .rowMenu().help("Open a repository with its own setting for \(server.name)")
            }
            LateProgress(isActive: store.isPending(.server(server.name)))
            Toggle("Use \(server.name) by default on this Mac", isOn: enabled)
                .toggleStyle(.switch).hidesLabel(isOn: enabled).controlSize(.small)
                .disabled(!store.canUseSettings || store.isPending(.server(server.name)))
                .help("Changes the default for eligible repositories. Overrides stay as they are.")
        }
        .frame(minHeight: 36)
    }
}
