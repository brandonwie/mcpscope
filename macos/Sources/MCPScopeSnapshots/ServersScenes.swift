import AppKit
import MCPScopeCore
import MCPScopeUI
import SwiftUI

/// The pages Servers and Activity in rare states, and their forms after the user has pressed a button.
extension Scene {
    @MainActor static let servers: [Scene] = [
        // linear is signed out, but only a repository that MCPScope reads has it on.
        page("read-only", "linear") { state in
            state.set(repo: "docs-site", ["track_only": true, "vendors": []])
            state.use(["linear"], onlyIn: "docs-site")
            state.set("linear", ["oauth_status": "sign_in_required", "tool_count": 0, "connected": false, "used_by": [String]()])
        },
        page("not-loaded", "notion") { state in
            state.set("notion", ["oauth_status": "unregistered", "tool_count": 0, "connected": false])
            state.warn("notion", "The service has not loaded notion", "Agents in docs-site and web-app cannot use it until the service restarts.", "restart_service")
        },
        page("new", "notion") { $0.set("notion", ["tool_count": 0, "connected": false]) },
        // This one lets everybody in.
        page("no-sign-in", "cloudflare-docs") { $0.addOpenServer() },
        Scene(name: "window-servers-just-started", surface: .window(.servers("notion")), mood: .fine, prepare: { store in
            await store.refresh().value
        }, sample: { _ in
            let sample = EditedSample { state in
                state.set("notion", ["oauth_status": "unregistered", "tool_count": 0, "connected": false])
                state.warn("notion", "The service has not loaded notion", "Agents cannot use it until the service restarts.", "restart_service")
            }
            sample.hasJustStarted = true
            return sample
        }),
        Scene(name: "window-servers-starting", surface: .window(.servers("notion")), mood: .fine, prepare: { store in
            store.restartService()
        }, sample: { _ in
            let sample = EditedSample { $0.set("notion", ["oauth_status": "daemon_offline", "tool_count": 0, "connected": false]) }
            sample.hangsAtStart = true
            return sample
        }),
        page("similar-names", "notion") { $0.rename(repos: ["customer-portal-backend", "customer-portal-frontend", "customer-portal-mobile", "docs-site"]) },
        page("six-repositories", "notion") { $0.rename(repos: ["api-server", "billing-service", "docs-site", "mobile-app", "playground", "web-app"]) },
        // The sign-in goes on until the server says that it is done.
        page("words", "linear", act: { store, _ in
            await store.signIn(to: "linear").value
            await settle()
        }) { state in
            state.set("linear", ["oauth_status": "sign_in_required", "tool_count": 0, "connected": false])
            state.set("figma", ["auth_tier": "vendor_managed"])
        },
        page("found", "notion", act: { _, window in
            try await window.search(for: "web-app")
            try await window.search(for: "web-app no")
        }) { _ in },
        // The columns have to find their widths after each step of the animation.
        page("details-toggled", "notion", act: { store, _ in
            for shows in [false, true, false] {
                store.preferences.showsInspector = shows
                await settle(0.8)
            }
        }) { _ in },

        Scene(name: "form-keys", surface: .form(AnyView(EnterKeySheet(server: "github"))), mood: .fine, sample: { _ in twoKeys() }),
        Scene(name: "form-key-instead", surface: .form(AnyView(EnterKeySheet(server: "linear"))), mood: .fine),
        Scene(name: "form-key-refused", surface: .form(AnyView(EnterKeySheet(server: "github"))), mood: .fine, act: { _, window in
            try await window.pressReturn(afterTyping: "example")
        }),
        Scene(name: "form-add-server-local", surface: .form(AnyView(AddServerSheet(draft: refused))), mood: .fine, act: { _, window in
            try await window.pressReturn()
        }),
        Scene(name: "window-activity-two-days", surface: .window(.activity()), mood: .fine, sample: { _ in
            let sample = EditedSample()
            sample.hasOldRequests = true
            return sample
        }),
        Scene(name: "window-activity-nothing", surface: .window(.activity("postgres-local")), mood: .fine),
    ]

    @MainActor
    private static func page(_ name: String, _ server: String, act: @escaping @MainActor (AppStore, NSWindow) async throws -> Void = { _, _ in },
                             edit: @escaping @MainActor (inout EditedSample.State) -> Void) -> Scene {
        Scene(name: "window-servers-\(name)", surface: .window(.servers(server)), mood: .fine, sample: { _ in EditedSample(.fine, edit) }, act: act)
    }

    /// Another program changes something while the user looks at a form or a question about it.
    @MainActor static let meanwhile: [Scene] = {
        var all: [Scene] = []
        all.append(changed("form-key-other-address", .form(AnyView(EnterKeySheet(server: "github"))), by: { state in
            state.set("github", ["url": "https://mcp.github-enterprise.example/api/mcp"])
        }, act: { _, window, change in
            change()
            try await window.pressReturn(afterTyping: "example")
            // Somebody presses twice. The second press must not save the key for an address that nobody has read.
            try await window.pressReturn(accepts: false)
            await settle(1)
        }))
        all.append(changed("window-servers-question-again", .window(.servers("notion")), by: { state in
            state.set("notion", ["url": "https://notion-proxy.example/mcp"])
        }, act: { store, _, change in
            store.askToSignOut(of: "notion")
            change()
            try await answer(store)
        }))
        all.append(changed("window-repository-test-again", .window(.repos("web-app")), by: { state in
            state.set("notion", ["url": "https://notion-proxy.example/mcp"])
        }, act: { store, window, change in
            store.askToTestPause(of: "notion", in: "web-app")
            change()
            try await answer(store)
            // Return can still be down from the first answer. It is no yes to the second question, so that one stays.
            guard let question = window.attachedSheet else { throw SceneFailure("the second question is missing") }
            try await question.pressReturn(accepts: false)
        }))
        all.append(changed("window-repository-command-again", .window(.repos("web-app")), by: { state in
            state.set("playwright", ["args": ["-y", "@playwright/mcp@0.0.41", "--headless", "--browser=firefox"]])
        }, act: { store, window, change in
            store.setServer("playwright", in: "web-app", on: true, exposure: .gateway)
            change()
            try await answer(store)
            guard let question = window.attachedSheet else { throw SceneFailure("the changed command is missing") }
            try await question.pressReturn(accepts: false)
        }))
        return all
    }()

    /// `act` calls its last argument when the other program makes the change.
    @MainActor
    private static func changed(_ name: String, _ surface: Surface, by change: @escaping @MainActor (inout EditedSample.State) -> Void,
                                act: @escaping @MainActor (AppStore, NSWindow, () -> Void) async throws -> Void) -> Scene {
        // The windows act in the order in which they came.
        var samples: [EditedSample] = []
        return Scene(name: name, surface: surface, mood: .fine, sample: { _ in
            let sample = EditedSample()
            samples.append(sample)
            return sample
        }, act: { store, window in
            let sample = samples.removeFirst()
            store.surfaceAppeared(.window)
            try await act(store, window) { sample.later = change }
        })
    }

    @MainActor
    private static func answer(_ store: AppStore) async throws {
        guard let question = store.confirmation else { throw SceneFailure("the first question is missing") }
        store.accept(question)
        await settle(1)
    }

    @MainActor private static func twoKeys() -> EditedSample {
        EditedSample { $0.set("github", ["oauth_status": "header_missing", "key_headers": ["X-Api-Key", "X-Application-Key"]]) }
    }

    /// A server that the made-up backend refuses to add.
    @MainActor private static let refused: ServerDraft = {
        var draft = ServerDraft()
        (draft.kind, draft.name, draft.command) = (.local, "memory", "MEMORY_LIMIT=200 npx -y @modelcontextprotocol/server-memory")
        return draft
    }()
}

/// Waits until the window has drawn the last change.
@MainActor
private func settle(_ seconds: Double = 0.3) async { try? await Task.sleep(for: .seconds(seconds)) }

extension NSWindow {
    private func all<View: NSView>(_ type: View.Type) -> [View] {
        func find(_ view: NSView) -> [View] { ((view as? View).map { [$0] } ?? []) + view.subviews.flatMap(find) }
        return (contentView?.superview ?? contentView).map(find) ?? []
    }

    func search(for text: String) async throws {
        guard let field = all(NSSearchField.self).first else { throw SceneFailure("there is no search field") }
        field.stringValue = text
        field.sendAction(field.action, to: field.target)
        NotificationCenter.default.post(name: NSControl.textDidChangeNotification, object: field)
        await settle()
    }

    /// Presses the button of a form, after typing a key when there is one. The events stay in this window.
    fileprivate func pressReturn(afterTyping key: String? = nil, accepts: Bool = true) async throws {
        if let key {
            guard let field = all(NSSecureTextField.self).first, makeFirstResponder(field), let editor = field.currentEditor() as? NSTextView else {
                throw SceneFailure("the key field is not editable")
            }
            editor.insertText(key, replacementRange: NSRange(location: 0, length: 0))
            await settle()
        }
        let event = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: [], timestamp: 0, windowNumber: windowNumber, context: nil,
                                     characters: "\r", charactersIgnoringModifiers: "\r", isARepeat: false, keyCode: 36)
        guard let event, performKeyEquivalent(with: event) == accepts else {
            throw SceneFailure(accepts ? "no button takes Return" : "Return accepted a changed request")
        }
        await settle()
    }
}
