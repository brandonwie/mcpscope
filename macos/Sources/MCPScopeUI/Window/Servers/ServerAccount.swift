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
        case .notNeeded: return "No sign-in needed"
        case .unknown, .byAgent: return usesKey ? "Uses a key" : "Uses an account"
        }
    }

    private var detail: String? {
        switch server.signIn {
        case .signedIn:
            return server.howLongSignedIn()
        case .secretStored, .secretMissing:
            return server.keyHeaders.isEmpty ? nil : "Sent in \(server.keyHeaders.inWords)"
        case .unknown:
            return store.whyNoAccount(of: server)
        case .required:
            return server.isPaused ? "Resume the server to sign in." : "One sign-in for every agent"
        case .notNeeded, .byAgent:
            return nil
        }
    }

    @ViewBuilder
    private var buttons: some View {
        if server.isUnknownToService {
            if !store.isServiceNew, !store.firstLinesOffer(.restartService, for: server.name) {
                Button("Restart Service") { store.restartService() }
                    .disabled(store.isPending(.global(.service)) || store.startObstacle != nil)
                    .help(store.startObstacle.map { "\($0.title)." } ?? "")
            }
        } else {
            signInOrKey
        }
    }

    @ViewBuilder
    private var signInOrKey: some View {
        let can = store.controls(of: server)
        switch can.key {
        case .replace?:
            HStack {
                Button("Replace Key…") { store.keyRequest = server.name }
                Button("Remove Key…") { store.askToRemoveKey(of: server.name) }
            }
            .disabled(can.keyObstacle != nil).help(can.keyObstacle ?? "")
        case .enter?:
            if !store.firstLinesOffer(.setHeader, for: server.name) {
                Button("Enter Key…") { store.keyRequest = server.name }
                    .disabled(can.keyObstacle != nil).help(can.keyObstacle ?? "")
            }
        case .insteadOfSignIn?:
            HStack {
                if server.signIn == .signedIn {
                    Button("Sign Out…") { store.askToSignOut(of: server.name) }
                } else if store.canSignIn(to: server.name), !store.firstLinesOffer(.signIn, for: server.name) {
                    Button(store.isSigningIn(to: server.name) ? "Open Again" : "Sign In") { store.signIn(to: server.name) }
                        .disabled(store.isPending(.server(server.name)) || store.isServiceStarting)
                }
                // Not every server has a page to sign in. For one that works, the menu has the same.
                if server.signIn == .required { Button("Use a Key…") { store.keyRequest = server.name } }
            }
            .disabled(can.keyObstacle != nil).help(can.keyObstacle ?? "")
        case nil:
            EmptyView()
        }
    }
}

extension CatalogServerRow {
    /// How long the sign-in lasts, as far as the status tells.
    package func howLongSignedIn(now: Date = .now) -> String {
        guard let end = tokenExpiryDate else { return "One sign-in for every agent" }
        // A sign-in that is still there after its date can only be one that MCPScope renews.
        if end < now { return "Renews automatically" }
        // Many servers give one hour. Then the date says nothing.
        let isToday = Calendar.current.isDate(end, inSameDayAs: now)
        return "Valid until \(end.formatted(date: isToday ? .omitted : .long, time: isToday ? .shortened : .omitted)), then MCPScope tries to renew it."
    }
}

extension AppStore {
    /// Why nobody can say now if a server has its account or its key.
    public func whyNoAccount(of server: CatalogServerRow) -> String {
        if let serviceObstacle { return serviceObstacle }
        if server.isPaused { return "Resume the server to see more." }
        if server.isUnknownToService { return isServiceNew ? "The service is still loading this server." : "The service has not loaded this server." }
        return "Unknown state: \(server.oauthStatus ?? "none")"
    }
}
