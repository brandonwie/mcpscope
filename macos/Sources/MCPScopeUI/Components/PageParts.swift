import SwiftUI

/// A part of a page with a heading, optional leading symbol, and a small control or link at its right end.
struct PageSection<Content: View, Aside: View>: View {
    let title: String
    let symbol: String?
    @ViewBuilder let content: Content
    @ViewBuilder let aside: Aside

    init(
        _ title: String,
        symbol: String? = nil,
        @ViewBuilder content: () -> Content,
        @ViewBuilder aside: () -> Aside = { EmptyView() }
    ) {
        self.title = title
        self.symbol = symbol
        self.content = content()
        self.aside = aside()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .center, spacing: 8) {
                HStack(spacing: 7) {
                    if let symbol {
                        Image(systemName: symbol)
                            .font(.system(size: 13.5, weight: .semibold))
                            .foregroundStyle(.brandInk)
                            .accessibilityHidden(true)
                    }
                    Text(title)
                        .font(.sectionTitle)
                        .accessibilityAddTraits(.isHeader)
                }
                Spacer(minLength: 12)
                aside.font(.callout)
            }
            content
        }
    }
}

/// A crafted elevated surface card used for grouped sections on overview and landing views.
struct SectionCard<Content: View>: View {
    var padding: CGFloat = 18
    var tint: StateGlyph? = nil
    @ViewBuilder let content: Content

    var body: some View {
        content
            .padding(padding)
            .frame(maxWidth: .infinity, alignment: .leading)
            .cardContainer(tint: tint)
    }
}

/// The sign in front of a row that opens and closes.
struct Chevron: View {
    let isOpen: Bool

    var body: some View {
        Image(systemName: "chevron.right")
            .font(.system(size: 11.5, weight: .semibold))
            .foregroundStyle(.detail)
            .rotationEffect(.degrees(isOpen ? 90 : 0))
            .accessibilityHidden(true)
    }
}

/// A grouped form in the middle of a wide window.
struct PageForm<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        GeometryReader { page in
            Form { content }
                .formStyle(.grouped)
                .scrollContentBackground(.hidden)
                .background(.appCanvas)
                .environment(\.defaultMinListRowHeight, 44)
                .tint(Theme.brand)
                // The empty sides scroll too, and the scroll bar stands at the edge of the window.
                .contentMargins(.horizontal, max(0, (page.size.width - Theme.formWidth) / 2), for: .scrollContent)
        }
    }
}
