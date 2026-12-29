import SwiftUI

/// The five facts as a responsive grid of clickable cards. Only a fact that needs attention gets a warning glyph and tint.
struct FactStrip: View {
    @Environment(AppStore.self) private var store

    private let columns = [GridItem(.adaptive(minimum: 152, maximum: 280), spacing: 12)]

    var body: some View {
        LazyVGrid(columns: columns, alignment: .leading, spacing: 12) {
            ForEach(store.overviewFacts) { fact in
                FactButton(fact: fact)
            }
        }
    }
}

private struct FactButton: View {
    @Environment(AppStore.self) private var store
    @Environment(\.colorSchemeContrast) private var contrast
    let fact: OverviewFact
    @State private var isHovered = false

    var body: some View {
        Button { store.show(fact.place) } label: {
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 6) {
                    Image(systemName: fact.kind.symbol)
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(fact.glyph.map { AnyShapeStyle($0.color) } ?? AnyShapeStyle(.brandInk))
                        .accessibilityHidden(true)
                    Text(fact.kind == .commandLineTool ? "Command line" : fact.kind.title)
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(.detail)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                    Image(systemName: "chevron.right")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(.detail)
                        .opacity(isHovered || contrast == .increased ? 0.95 : 0.4)
                        .accessibilityHidden(true)
                }

                HStack(alignment: .center, spacing: 6) {
                    if let glyph = fact.glyph {
                        GlyphView(glyph: glyph, size: 14)
                    }
                    Text(fact.value)
                        .font(.metricValue)
                        .foregroundStyle(.primary)
                        .lineLimit(2)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 14)
            .frame(maxWidth: .infinity, minHeight: 74, alignment: .topLeading)
            .cardContainer(radius: Theme.cardRadius, tint: fact.glyph, isHovered: isHovered)
            .contentShape(RoundedRectangle(cornerRadius: Theme.cardRadius, style: .continuous))
        }
        .buttonStyle(.plain)
        .onHover { isHovered = $0 }
        .help(fact.help)
        .accessibilityLabel(fact.kind.title)
        .accessibilityValue([fact.value, fact.glyph?.label].compactMap { $0 }.joined(separator: ", "))
        .accessibilityHint(fact.help)
    }
}
