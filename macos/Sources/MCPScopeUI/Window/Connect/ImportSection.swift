import MCPScopeCore
import SwiftUI

/// The second part of the page: the servers in the settings of the agents, and which of them to add.
struct ImportSection: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        Section {
            if let draft = store.imports.value {
                rows(ImportList(draft), draft)
            } else if let error = store.imports.error {
                FactRow("MCPScope could not read the settings of your agents", error, glyph: .problem) {
                    LateProgress(isActive: store.imports.isLoading)
                    Button("Try Again") { store.loadImports() }
                }
            } else {
                HStack(spacing: Theme.gap) {
                    ProgressView().controlSize(.small)
                    Text("Reading the settings of your agents…")
                }
            }
        } header: {
            header
        }
    }

    private var list: ImportList? { store.imports.value.map { ImportList($0) } }

    private var header: some View {
        HStack(alignment: .lastTextBaseline) {
            PartHeading(title: "Servers Your Agents Already Have", text: [list?.summary, list?.promise ?? "MCPScope only reads these files."]
                .compactMap { $0 }.joined(separator: " "))
            Spacer(minLength: Theme.gap)
            if list?.offersAll == true, let draft = store.imports.value {
                Button(draft.isEverythingSelected ? "Select None" : "Select All") {
                    store.setAllImports(selected: !draft.isEverythingSelected)
                }
                .buttonStyle(.link)
                .font(.detail)
                .disabled(isImporting)
            }
        }
    }

    /// The import goes on with the choices from the moment of the click.
    private var isImporting: Bool { store.isPending(.global(.importing)) }

    @ViewBuilder
    private func rows(_ list: ImportList, _ draft: ImportDraft) -> some View {
        let isOne = list.rows.count == 1
        ForEach(list.rows) { row in ImportRow(row: row) }
        if list.rows.isEmpty { Text(list.emptyText).foregroundStyle(.detail) }
        else if !list.known.isEmpty { knownServers(list.known) }
        if !list.warnings.isEmpty { warnings(list.warnings) }
        if draft.offersSecrets {
            OptionRow("Also store the keys",
                      "MCPScope copies the keys of \(list.withKeys) from these files into its encrypted store on this Mac.",
                      isOn: Binding { draft.storesSecrets } set: { store.setImportStoresSecrets($0) })
                .disabled(isImporting)
        }
        if draft.offersRemoval {
            OptionRow("Also remove \(isOne ? "it" : "them") from the global settings",
                      "MCPScope makes a backup first. Every repository that MCPScope does not manage loses \(isOne ? "this server" : "these servers").",
                      isOn: Binding { draft.removesGlobalEntries } set: { store.setImportRemovesGlobalEntries($0) })
                .disabled(isImporting)
        }
        // The list above is from the last time that it worked.
        if let error = store.imports.error { FactRow("MCPScope could not read these settings again", error, glyph: .problem) {} }
        HStack(spacing: Theme.gap) {
            if !list.rows.isEmpty {
                Text(isOne ? "The server is off at first. You turn it on in a repository." : "The servers are off at first. You turn them on in a repository.")
                    .font(.detail).foregroundStyle(.detail)
            }
            Spacer(minLength: 16)
            LateProgress(isActive: store.imports.isLoading || isImporting)
            Button("Check Again") { store.loadImports() }
            if !list.rows.isEmpty {
                Button(list.button) { store.importSelected() }.disabled(!list.canImport || isImporting)
            }
        }
    }

    private func knownServers(_ names: [String]) -> some View {
        Text("Already in MCPScope: \(names.joined(separator: ", "))").font(.detail).foregroundStyle(.detail)
    }

    private func warnings(_ texts: [String]) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(texts, id: \.self) { text in
                HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
                    GlyphView(glyph: .problem, size: 13)
                    Text(text).textSelection(.enabled)
                }
            }
        }
        .fixedSize(horizontal: false, vertical: true)
    }
}

/// One server with its check box, the agents that have it, and a reason when it cannot be chosen.
private struct ImportRow: View {
    @Environment(AppStore.self) private var store
    let row: ImportList.Row

    var body: some View {
        Toggle(isOn: Binding { row.isSelected } set: { store.setImport(row.candidate, selected: $0) }) {
            HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
                VStack(alignment: .leading, spacing: 1) {
                    Text(row.candidate.name).foregroundStyle(row.canSelect ? AnyShapeStyle(.primary) : AnyShapeStyle(.detail))
                    if let note = row.note { Text(note).font(.detail).foregroundStyle(.detail) }
                }
                Spacer(minLength: 16)
                Text(row.agents).font(.detail).foregroundStyle(.detail)
            }
        }
        .toggleStyle(.checkbox)
        .disabled(!row.canSelect || store.isPending(.global(.importing)))
    }
}
