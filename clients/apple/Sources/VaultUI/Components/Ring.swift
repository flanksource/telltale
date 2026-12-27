import SwiftUI

/// Ring is every group that has to agree, each apart from the others, with a
/// part for each holder that it needs.
struct Ring<Center: View>: View {
    struct Part: Equatable, Identifiable {
        var id: Int
        var from, to: Double
        var isDone: Bool
        var isYours: Bool
    }

    var groups: [HolderGroup]
    var done: Tone
    var open: Tone
    /// For the group of who looks at it, when it stands out.
    var yours: Tone?
    @ViewBuilder var center: () -> Center

    /// Degrees from the top, clockwise. Groups are further apart than the parts
    /// of one group.
    static func parts(_ groups: [HolderGroup]) -> [Part] {
        let between = groups.count > 1 ? 11.0 : 0, within = 5.0
        let arc = 360 / Double(max(groups.count, 1))
        var parts: [Part] = []
        for (index, group) in groups.enumerated() {
            let need = max(group.need, 1)
            let length = (arc - between - within * Double(need - 1)) / Double(need)
            for i in 0..<need {
                let from = arc * Double(index) + between / 2 + (length + within) * Double(i)
                parts.append(Part(id: parts.count, from: from, to: from + length, isDone: i < group.agreed.count, isYours: group.you != nil))
            }
        }
        return parts
    }

    var body: some View {
        GeometryReader { space in
            let side = min(space.size.width, space.size.height)
            ZStack {
                ForEach(Self.parts(groups)) { part in
                    Circle().trim(from: part.from / 360, to: part.to / 360)
                        .stroke(.tone(part.isDone ? (part.isYours ? yours ?? done : done) : open), lineWidth: side * 0.1125)
                        .rotationEffect(.degrees(-90))
                        .padding(side * 0.0875)
                }
                center()
            }
            .frame(width: side, height: side)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .accessibilityElement()
        .accessibilityLabel(label)
    }

    private var label: String {
        let open = groups.filter { !$0.isMet }.map(\.name)
        let met = "\(groups.count - open.count) of \(groups.count) groups agree."
        return open.isEmpty ? met : met + " Still open: " + open.joined(separator: ", ") + "."
    }
}

/// GroupPanels say who has agreed, in a panel for each group.
struct GroupPanels: View {
    var groups: [HolderGroup]
    @Environment(\.palette) private var palette
    @Environment(\.textScale) private var scale
    @Environment(\.dynamicTypeSize) private var type

    var body: some View {
        let isLarge = type.isAccessibilitySize || scale > 1.4
        let layout = isLarge ? AnyLayout(VStackLayout(alignment: .leading, spacing: 10)) : AnyLayout(HStackLayout(alignment: .top, spacing: 10))
        layout {
            ForEach(groups) { group in
                VStack(alignment: .leading, spacing: 7) {
                    HStack(spacing: 4) {
                        ForEach(0..<max(group.need, 1), id: \.self) { bar(isDone: $0 < group.agreed.count) }
                    }
                    Text(group.name).sized(14, .bold).whole()
                    Text(group.isMet && group.note.isEmpty ? group.agreed.joined(separator: ", ") : group.note).sized(14).whole()
                }
                .padding(10)
                .frame(maxWidth: .infinity, maxHeight: isLarge ? nil : .infinity, alignment: .topLeading)
                .background(RoundedRectangle(cornerRadius: 12).fill(.tone(group.you == nil ? palette.theirs : palette.yours)))
                .accessibilityElement(children: .ignore)
                .accessibilityLabel("\(group.name): \(group.agreed.count) of \(group.need) needed. \(group.note)")
            }
        }
        .fixedSize(horizontal: false, vertical: true)
    }

    private func bar(isDone: Bool) -> some View {
        Capsule().fill(isDone ? palette.link.color : .clear)
            .overlay(Capsule().strokeBorder(.tone(palette.dash), style: StrokeStyle(lineWidth: 2, dash: [4, 3])).opacity(isDone ? 0 : 1))
            .frame(height: 12)
    }
}

/// SharePanels are the holders of a secret's shares, in a panel for each group.
struct SharePanels: View {
    var groups: [HolderGroup]
    @Environment(\.palette) private var palette
    @Environment(\.textScale) private var scale

    var body: some View {
        let layout = scale > 1.4 ? AnyLayout(VStackLayout(alignment: .leading, spacing: 10)) : AnyLayout(HStackLayout(alignment: .top, spacing: 10))
        layout {
            ForEach(groups) { group in
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 4) {
                        ForEach(group.members, id: \.self) { member in
                            RoundedRectangle(cornerRadius: 7).fill(.tone(member == group.you ? palette.link : palette.ground))
                                .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(.tone(palette.link), lineWidth: 2))
                                .frame(width: 24, height: 24)
                        }
                    }
                    Text("\(group.name)\n\(group.need) needed").sized(13).foregroundStyle(.tone(palette.panelQuiet)).whole()
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(RoundedRectangle(cornerRadius: 12).fill(.tone(group.you == nil ? palette.theirs : palette.yours)))
                .accessibilityElement(children: .ignore)
                .accessibilityLabel("\(group.name): \(group.need) needed of \(group.members.joined(separator: ", "))." + (group.you == nil ? "" : " One share is yours."))
            }
        }
    }
}
