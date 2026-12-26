import MCPScopeCore

/// What the form for a key asks. Where a server uses a sign-in, the user agrees to more than to save a key.
package struct KeyQuestion: Equatable {
    package let title, explanation, button: String
    /// The key may take the place of a sign-in.
    package let replacesSignIn: Bool

    package init(for server: String, _ row: CatalogServerRow?) {
        let hasSeveral = (row?.keyHeaders.count ?? 0) > 1
        let safety = "MCPScope keeps \(hasSeveral ? "each key" : "the key") encrypted on this Mac and sends it to \(server). Your agents never see it."
        replacesSignIn = row?.authTier == "broker"
        if replacesSignIn, row?.signIn != .notNeeded {
            title = "Use a key for \(server) instead of a sign-in?"
            explanation = "The key takes the place of the sign-in for every repository and every agent. \(safety) "
                + "Remove the key later to use the sign-in again."
            button = "Use Key"
        } else {
            title = "\(row?.signIn == .secretStored ? "Replace" : "Enter") the \(hasSeveral ? "keys" : "key") for \(server)"
            explanation = safety
            button = hasSeveral ? "Save" : "Save Key"
        }
    }
}
