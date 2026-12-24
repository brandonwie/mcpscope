import MCPScopeCore
import SwiftUI

/// The account or the key that a remote server uses. One sign-in serves every repository and every agent.
struct ServerAccount: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow

    var body: some View {
        PageSection("Account") {
            VStack(alignment: .leading, spacing: 4) {
                Text(state)
                if let detail { Text(detail).font(.detail).foregroundStyle(.detail) }
                buttons.padding(.top, 4)
            }
            .fixedSize(horizontal: false, vertical: true)
        }
    }

    private var usesKey: Bool { server.authTier == "vaulted_header" }

    private var state: String {
        switch server.signIn {
        case .signedIn: return "Signed in"
        case .required: return "Signed out"
        case .secretStored: return "Key saved"
        case .secretMissing: return "Key missing"
        case .unknown, .notNeeded, .byAgent: return usesKey ? "Uses a key" : "Uses an account"
        }
    }

    private var detail: String? {
        switch server.signIn {
        case .signedIn:
            guard let date = server.tokenExpiryDate else { return "One sign-in for every agent" }
            // A sign-in that is still there after its date can only be one that MCPScope renews.
            return date < .now ? "Renews automatically" : "Valid until \(date.formatted(date: .long, time: .omitted)), then MCPScope tries to renew it."
        case .secretStored, .secretMissing:
            return server.keyHeaders.isEmpty ? nil : "Sent in \(server.keyHeaders.formatted())"
        case .unknown:
            return server.isPaused ? "Resume the server to see more." : "Start the service to see more."
        case .required:
            return "One sign-in for every agent"
        case .notNeeded, .byAgent:
            return nil
        }
    }

    @ViewBuilder
    private var buttons: some View {
        switch store.controls(of: server).key {
        case .replace?:
            HStack {
                Button("Replace Key…") { store.keyRequest = server.name }
                Button("Remove Key…") { store.askToSignOut(of: server.name) }
            }
        case .enter? where !headlineOffers(.setHeader):
            Button("Enter Key…") { store.keyRequest = server.name }
        case .enter?, nil:
            if server.signIn == .signedIn {
                Button("Sign Out…") { store.askToSignOut(of: server.name) }
            } else if store.canSignIn(to: server.name), !headlineOffers(.signIn) {
                Button(store.isSigningIn(to: server.name) ? "Open Again" : "Sign In") { store.signIn(to: server.name) }
                    .disabled(store.isPending(.server(server.name)))
            }
        }
    }

    /// The first lines of the inspector have the button already when an agent misses the server.
    private func headlineOffers(_ action: AttentionItem.Action) -> Bool {
        store.attention.contains { $0.server == server.name && $0.action == action }
    }
}
