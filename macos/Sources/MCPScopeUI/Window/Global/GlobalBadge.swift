import SwiftUI

/// Clickable pill indicator shown on repository and panel rows when a server is covered by Global.
/// Navigates to the Global screen instead of toggling the underlying repository entry.
struct GlobalLinkBadge: View {
    let owner: String
    let serverName: String
    var compact: Bool = false
    let action: () -> Void

    @State private var isHovered = false
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.colorSchemeContrast) private var contrast

    private var title: String {
        if compact || owner == serverName { return "Global" }
        return "Global via \(owner)"
    }

    private var tooltip: String {
        if owner == serverName {
            return "\(serverName) is on globally. Click to manage it in Global."
        }
        return "\(serverName) is covered globally by \(owner). Click to manage \(owner) in Global."
    }

    var body: some View {
        Button(action: action) {
            HStack(spacing: compact ? 4 : 5) {
                Image(systemName: "globe")
                    .font(.system(size: compact ? 11 : 12, weight: .semibold))
                    .accessibilityHidden(true)
                Text(title)
                    .font(.system(size: compact ? 11.5 : 12.5, weight: .semibold))
                    .lineLimit(1)
                    .truncationMode(.middle)
                Image(systemName: "chevron.right")
                    .font(.system(size: compact ? 8.5 : 9.5, weight: .bold))
                    .opacity(isHovered || contrast == .increased ? 0.95 : 0.65)
                    .accessibilityHidden(true)
            }
            .foregroundStyle(.brandInk)
            .padding(.horizontal, compact ? 8 : 10)
            .frame(minHeight: compact ? 24 : 28)
            .background {
                ZStack {
                    Capsule()
                        .fill(isHovered ? AnyShapeStyle(Theme.brand.opacity(colorScheme == .dark ? 0.28 : 0.18)) : AnyShapeStyle(.brandWash))
                    Capsule()
                        .strokeBorder(
                            isHovered || contrast == .increased
                                ? Theme.brand
                                : Theme.brand.opacity(colorScheme == .dark ? 0.42 : 0.30),
                            lineWidth: contrast == .increased ? 1.5 : 1
                        )
                }
            }
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .onHover { isHovered = $0 }
        .help(tooltip)
        .accessibilityLabel(owner == serverName ? "\(serverName), Global" : "\(serverName), Global via \(owner)")
        .accessibilityHint("Opens \(owner) in Global")
    }
}
