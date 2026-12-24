import SwiftUI

/// The five facts in one row, quiet words over the value. Only a fact that is not fine gets a symbol.
struct FactStrip: View {
    @Environment(AppStore.self) private var store

    var body: some View {
        HStack(alignment: .top, spacing: 0) {
            ForEach(store.overviewFacts) { FactButton(fact: $0).frame(maxWidth: .infinity, alignment: .leading) }
        }
        // The words start at the edge of the page. The highlight of a fact reaches a little further.
        .padding(.horizontal, Theme.pageEdge - FactButton.inset)
        .padding(.vertical, 10)
    }
}

private struct FactButton: View {
    static let inset: CGFloat = 8

    @Environment(AppStore.self) private var store
    let fact: OverviewFact
    @State private var isHovered = false

    var body: some View {
        Button { store.show(fact.place) } label: {
            VStack(alignment: .leading, spacing: 3) {
                Text(fact.kind.title).font(.detail).foregroundStyle(.detail)
                HStack(spacing: 5) {
                    Text(fact.value).fontWeight(.medium)
                    if let glyph = fact.glyph { GlyphView(glyph: glyph, size: 13) }
                }
            }
            .lineLimit(1)
            // The smallest window is a little too narrow for the longest words. They stay above 11 points.
            .minimumScaleFactor(0.92)
            .padding(.horizontal, FactButton.inset)
            .padding(.vertical, 6)
            .background(.quaternary.opacity(isHovered ? 0.6 : 0), in: RoundedRectangle(cornerRadius: 6))
            .contentShape(RoundedRectangle(cornerRadius: 6))
        }
        .buttonStyle(.plain)
        .onHover { isHovered = $0 }
        .help(fact.help)
        .accessibilityLabel(fact.kind.title)
        .accessibilityValue([fact.value, fact.glyph?.label].compactMap { $0 }.joined(separator: ", "))
        .accessibilityHint(fact.help)
    }
}
