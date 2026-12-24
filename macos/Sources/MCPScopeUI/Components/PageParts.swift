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

/// A grouped form in the middle of a wide window.
struct PageForm<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        Form { content }
            .formStyle(.grouped)
            .frame(maxWidth: Theme.formWidth)
            .frame(maxWidth: .infinity)
    }
}

extension Loadable {
    /// The first load runs, so there is nothing to show yet. Later loads never hide what is there.
    var isFirstLoad: Bool { value == nil && isLoading }
}
