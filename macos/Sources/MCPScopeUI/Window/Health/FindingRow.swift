import SwiftUI

/// One finding: the symbol, what is wrong, the files that it is about, and the button that repairs it.
struct FindingRow: View {
    @Environment(AppStore.self) private var store
    let finding: HealthFinding
    /// Its button is the one prominent button of the page.
    let isFirstProblem: Bool

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
            Group {
                if let glyph = finding.glyph { GlyphView(glyph: glyph, size: 15) } else { Color.clear.frame(height: 1) }
            }
            .frame(width: Theme.gutter)
            .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 3) {
                VStack(alignment: .leading, spacing: 3) {
                    Text(finding.title)
                    if let detail = finding.detail {
                        Text(detail).font(.detail).foregroundStyle(.detail).textSelection(.enabled).lineLimit(10)
                    }
                }
                // VoiceOver cannot name a group with text that can be selected.
                .accessibilityElement(children: .ignore)
                .accessibilityLabel(finding.sentence)
                .accessibilityAddTraits(.isStaticText)
                if !finding.places.isEmpty { PlaceList(places: finding.places) }
            }
            .fixedSize(horizontal: false, vertical: true)
            // A button reaches above the words beside it. The words always leave that room, so that nothing moves when a
            // button comes or goes.
            .padding(.top, 4)
            Spacer(minLength: 0)
            if let title = finding.button {
                LateProgress(isActive: store.isRepairing(finding))
                if isFirstProblem { button(title).buttonStyle(.borderedProminent) } else { button(title) }
            } else {
                CopyCommandButton(finding.command)
            }
        }
        .padding(.vertical, 2)
        .contextMenu { CopyCommandButton(finding.command) }
    }

    private func button(_ title: String) -> some View {
        Button(title) { store.repair(finding) }
            .accessibilityLabel("\(title), \(finding.title)")
            .disabled(store.isRepairing(finding))
    }
}

/// The files of a finding, at most four until the user asks for all.
private struct PlaceList: View {
    let places: [HealthFinding.Place]
    @State private var showsAll = false

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            ForEach(showsAll ? places : Array(places.prefix(4))) { place in
                VStack(alignment: .leading, spacing: 1) {
                    HStack(spacing: 6) {
                        Text((place.path as NSString).abbreviatingWithTildeInPath).lineLimit(1).truncationMode(.middle)
                        Text(place.agent).foregroundStyle(.detail).lineLimit(1).layoutPriority(1)
                    }
                    if let reason = place.reason { Text(reason).foregroundStyle(.detail) }
                }
                .accessibilityElement(children: .combine)
                .help(place.path)
                .contextMenu { FolderMenuItems(path: place.path) }
            }
            if places.count > 4, !showsAll {
                Button("Show All \(places.count)") { showsAll = true }.buttonStyle(.link)
            }
        }
        .font(.detail)
        .padding(.top, 2)
    }
}
