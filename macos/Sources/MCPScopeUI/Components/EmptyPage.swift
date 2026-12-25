import SwiftUI

/// A few words in the place of a page or a list that has nothing to show, and at times a button. The colours that the
/// system gives such words are too weak in light mode.
struct EmptyPage<Actions: View>: View {
    private let title: String
    private let symbol: String
    private let text: String
    private let actions: Actions

    init(_ title: String, symbol: String, text: String, @ViewBuilder actions: () -> Actions = { EmptyView() }) {
        (self.title, self.symbol, self.text, self.actions) = (title, symbol, text, actions())
    }

    var body: some View {
        ContentUnavailableView {
            Label { Text(title).foregroundStyle(.primary) } icon: { Image(systemName: symbol) }
        } description: {
            // It can be the text of an error, and somebody wants to look for that elsewhere.
            Text(text).foregroundStyle(.detail).textSelection(.enabled)
        } actions: {
            actions
        }
    }
}

/// The quiet line in the place where the details of a row appear, as long as no row is selected.
struct NoSelection: View {
    private let text: String
    init(_ text: String) { self.text = text }

    var body: some View {
        Text(text)
            .foregroundStyle(.detail)
            .multilineTextAlignment(.center)
            .padding(Theme.pageEdge)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

extension View {
    /// The words in the middle of a page of their own. The scroll view gives the page the same toolbar as every other page.
    func asPage() -> some View {
        GeometryReader { page in
            ScrollView { frame(maxWidth: .infinity, minHeight: page.size.height) }.scrollBounceBehavior(.basedOnSize)
        }
    }
}

extension EmptyPage where Actions == EmptyView {
    /// No row matches the words in the search field.
    init(search: String) {
        self.init("No Results for “\(search)”", symbol: "magnifyingglass", text: "Check the spelling or try another word.")
    }
}
