import SwiftUI

/// Crafted vector emblem modeled after MCPScope's switchboard app icon:
/// an emerald-teal tile housing three tactile switches (two on, one off).
struct BrandMark: View {
    var size: CGFloat = 26
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        let radius = size * 0.24
        ZStack {
            RoundedRectangle(cornerRadius: radius, style: .continuous)
                .fill(tileGradient)
            HStack(spacing: size * 0.085) {
                switchSlot(isOn: true)
                switchSlot(isOn: true)
                switchSlot(isOn: false)
            }
            .padding(.horizontal, size * 0.16)
            .padding(.vertical, size * 0.21)
            RoundedRectangle(cornerRadius: radius, style: .continuous)
                .strokeBorder(Color.white.opacity(contrast == .increased ? 0.55 : 0.22), lineWidth: max(0.75, size * 0.03))
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }

    private var tileGradient: LinearGradient {
        if contrast == .increased {
            return LinearGradient(
                colors: [Color(red: 0.08, green: 0.62, blue: 0.52), Color(red: 0.02, green: 0.36, blue: 0.40)],
                startPoint: .top,
                endPoint: .bottom
            )
        }
        return LinearGradient(
            colors: [
                Color(red: 0.24, green: 0.87, blue: 0.68),
                Color(red: 0.08, green: 0.67, blue: 0.57),
                Color(red: 0.01, green: 0.46, blue: 0.50),
            ],
            startPoint: .top,
            endPoint: .bottom
        )
    }

    private func switchSlot(isOn: Bool) -> some View {
        let slotWidth = size * 0.165
        let slotRadius = slotWidth * 0.45
        let capInset = max(0.75, size * 0.03)
        return GeometryReader { slot in
            let capHeight = max(2, (slot.size.height - capInset * 2) * 0.52)
            ZStack(alignment: isOn ? .top : .bottom) {
                RoundedRectangle(cornerRadius: slotRadius, style: .continuous)
                    .fill(Color(red: 0.01, green: 0.19, blue: 0.17))
                RoundedRectangle(cornerRadius: max(1, slotRadius - capInset * 0.5), style: .continuous)
                    .fill(isOn ? Color.white : Color(red: 0.56, green: 0.81, blue: 0.76))
                    .frame(height: capHeight)
                    .padding(capInset)
            }
        }
        .frame(width: slotWidth)
    }
}
