import SwiftUI

/// A part of a page with a heading, and with a small control or a link at its right end.
struct PageSection<Content: View, Aside: View>: View {
    let title: String
    @ViewBuilder let content: Content
    @ViewBuilder let aside: Aside

    init(_ title: String, @ViewBuilder content: () -> Content, @ViewBuilder aside: () -> Aside = { EmptyView() }) {
        self.title = title
        self.content = content()
        self.aside = aside()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .firstTextBaseline) {
                Text(title).font(.headline).accessibilityAddTraits(.isHeader)
                Spacer()
                aside.font(.callout)
            }
            content
        }
    }
}

/// The sign in front of a row that opens and closes.
struct Chevron: View {
    let isOpen: Bool

    var body: some View {
        Image(systemName: "chevron.right")
            .font(.system(size: 11, weight: .semibold))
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
                // The empty sides scroll too, and the scroll bar stands at the edge of the window.
                .contentMargins(.horizontal, max(0, (page.size.width - Theme.formWidth) / 2), for: .scrollContent)
        }
    }
}
