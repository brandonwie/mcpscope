import SwiftUI

/// A clear, welcoming empty state for a page or list that has nothing to show, with generous action buttons.
struct EmptyPage<Actions: View>: View {
    @Environment(\.colorSchemeContrast) private var contrast
    private let title: String
    private let symbol: String
    private let text: String
    private let actions: Actions

    init(_ title: String, symbol: String, text: String, @ViewBuilder actions: () -> Actions = { EmptyView() }) {
        (self.title, self.symbol, self.text, self.actions) = (title, symbol, text, actions())
    }

    var body: some View {
        VStack(spacing: 14) {
            ZStack {
                RoundedRectangle(cornerRadius: 16, style: .continuous)
                    .fill(.brandWash)
                    .strokeBorder(
                        contrast == .increased ? Theme.brand : Theme.brand.opacity(0.25),
                        lineWidth: contrast == .increased ? 1.5 : 1
                    )
                Image(systemName: symbol)
                    .font(.system(size: 24, weight: .semibold))
                    .foregroundStyle(.brandInk)
            }
            .frame(width: 56, height: 56)
            .accessibilityHidden(true)

            VStack(spacing: 6) {
                Text(title)
                    .font(.pageHeadline)
                    .foregroundStyle(.primary)
                    .multilineTextAlignment(.center)
                    .accessibilityAddTraits(.isHeader)
                // It can be the text of an error, and somebody wants to look for that elsewhere.
                Text(text)
                    .font(.callout)
                    .foregroundStyle(.detail)
                    .multilineTextAlignment(.center)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
            }

            if Actions.self != EmptyView.self {
                HStack(spacing: 10) { actions }
                    .controlSize(.large)
                    .padding(.top, 4)
            }
        }
        .frame(maxWidth: 440)
        .padding(32)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

/// The quiet line in the place where the details of a row appear, as long as no row is selected.
struct NoSelection: View {
    private let text: String
    init(_ text: String) { self.text = text }

    var body: some View {
        VStack(spacing: 10) {
            Image(systemName: "sidebar.right")
                .font(.system(size: 22, weight: .medium))
                .foregroundStyle(.detail)
                .accessibilityHidden(true)
            Text(text)
                .font(.callout)
                .foregroundStyle(.detail)
                .multilineTextAlignment(.center)
        }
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
