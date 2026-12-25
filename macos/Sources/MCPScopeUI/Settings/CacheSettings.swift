import MCPScopeCore
import SwiftUI

/// The answers that the service keeps in its memory.
struct CacheSettings: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        Section("Cache") {
            if let cache = store.cache {
                OptionRow("Cache read-only results",
                          "The same question gets the same answer from memory for one minute, or until an agent changes something on that server.",
                          isOn: Binding { cache.tier2Enabled } set: { store.setCachesReadOnlyResults($0) })
                HStack(alignment: .top) {
                    number(cache.hits.formatted(), "from the cache", "Answers from the cache since the service started")
                    number(cache.coalesced.formatted(), "shared requests", "Equal requests at the same time, answered with one")
                    number(cache.bytesSaved.formatted(.byteCount(style: .file)), "not loaded again", "Data that no server had to send again")
                }
                // Clearing sets this number to 0, so the user sees what the button did.
                FactRow(cache.entries == 1 ? "1 answer in memory" : "\(cache.entries.formatted()) answers in memory", nil) {
                    LateProgress(isActive: store.isPending(.global(.cache)))
                    Button("Clear Cache") { store.clearCache() }
                }
            } else {
                Text(whyEmpty).foregroundStyle(.detail)
            }
            SettingsProblem(item: .global(.cache))
        }
    }

    private var whyEmpty: String {
        switch store.overall {
        case .stopped: return "The cache is in the memory of the service, and the service is stopped."
        case .unreadable: return "MCPScope cannot read its state."
        case .starting, .fine, .needsAttention: return "Reading the state…"
        }
    }

    private func number(_ value: String, _ name: String, _ meaning: String) -> some View {
        VStack(alignment: .leading, spacing: 1) {
            Text(value).font(.system(size: 15, weight: .semibold)).monospacedDigit()
            Text(name).font(.detail).foregroundStyle(.detail)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
        .help(meaning)
    }
}
