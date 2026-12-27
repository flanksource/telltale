import SwiftUI

/// Tone is a colour as a number, so that tests can measure contrast.
struct Tone: Equatable {
    var hex: UInt32
    init(_ hex: UInt32) { self.hex = hex }

    private func part(_ shift: UInt32) -> Double { Double((hex >> shift) & 0xff) / 255 }
    var color: Color { Color(.sRGB, red: part(16), green: part(8), blue: part(0)) }

    private var luminance: Double {
        let linear = [part(16), part(8), part(0)].map { $0 <= 0.04045 ? $0 / 12.92 : pow(($0 + 0.055) / 1.055, 2.4) }
        return 0.2126 * linear[0] + 0.7152 * linear[1] + 0.0722 * linear[2]
    }

    func contrast(with other: Tone) -> Double {
        let (light, dark) = (max(luminance, other.luminance), min(luminance, other.luminance))
        return (light + 0.05) / (dark + 0.05)
    }
}

struct Palette: Equatable {
    var ground, ink, quiet, line, panel, panelQuiet, link, linkStrong: Tone
    var button, buttonInk, strong, strongInk, danger, alarm, dash: Tone
    var hero, heroInk, heroQuiet, ringDone, ringOpen, heroDanger: Tone
    var approved, approvedRing, track, yours, theirs: Tone

    static let light = Palette(
        ground: Tone(0xffffff), ink: Tone(0x131f3b), quiet: Tone(0x55617a), line: Tone(0xdfe4ee), panel: Tone(0xe8f0fe), panelQuiet: Tone(0x44506a), link: Tone(0x1f5fd0), linkStrong: Tone(0x174aa5),
        button: Tone(0x1f5fd0), buttonInk: Tone(0xffffff), strong: Tone(0x131f3b), strongInk: Tone(0xffffff), danger: Tone(0xb93815), alarm: Tone(0xb93815), dash: Tone(0x7c88a3),
        hero: Tone(0x131f3b), heroInk: Tone(0xffffff), heroQuiet: Tone(0xc3cee6), ringDone: Tone(0x7fb0ff), ringOpen: Tone(0x5b6a8c), heroDanger: Tone(0xffb59e),
        approved: Tone(0x1f5fd0), approvedRing: Tone(0xa9c8ff), track: Tone(0xbcd2f8), yours: Tone(0xd3e2fc), theirs: Tone(0xeef1f7))

    static let dark = Palette(
        ground: Tone(0x0d1426), ink: Tone(0xeef2fb), quiet: Tone(0xa9b5cf), line: Tone(0x2c3a5a), panel: Tone(0x1a2a4d), panelQuiet: Tone(0xc3cee6), link: Tone(0x8fb9ff), linkStrong: Tone(0xb9d2ff),
        button: Tone(0x7fb0ff), buttonInk: Tone(0x0d1426), strong: Tone(0xeef2fb), strongInk: Tone(0x131f3b), danger: Tone(0xff9d80), alarm: Tone(0x9c2f12), dash: Tone(0x8a97b5),
        hero: Tone(0x1b2b52), heroInk: Tone(0xffffff), heroQuiet: Tone(0xc3cee6), ringDone: Tone(0x7fb0ff), ringOpen: Tone(0x5b6a8c), heroDanger: Tone(0xffb59e),
        approved: Tone(0x1c55ba), approvedRing: Tone(0xa9c8ff), track: Tone(0x34508a), yours: Tone(0x2a4680), theirs: Tone(0x19233d))
}

private struct PaletteKey: EnvironmentKey { static let defaultValue = Palette.light }
private struct TextScaleKey: EnvironmentKey { static let defaultValue: Double = 1 }

extension EnvironmentValues {
    var palette: Palette {
        get { self[PaletteKey.self] }
        set { self[PaletteKey.self] = newValue }
    }
    /// How much larger somebody on a Mac wants text, which has no setting for it.
    public var textScale: Double {
        get { self[TextScaleKey.self] }
        set { self[TextScaleKey.self] = newValue }
    }
}

struct Themed: ViewModifier {
    @Environment(\.colorScheme) private var scheme
    func body(content: Content) -> some View {
        let palette = scheme == .dark ? Palette.dark : .light
        content.environment(\.palette, palette).foregroundStyle(palette.ink.color).background(palette.ground.color)
    }
}

private struct Sized: ViewModifier {
    @ScaledMetric private var size: CGFloat
    @Environment(\.textScale) private var scale
    let weight: Font.Weight

    init(_ size: CGFloat, _ weight: Font.Weight) {
        _size = ScaledMetric(wrappedValue: size, relativeTo: size >= 28 ? .largeTitle : size >= 18 ? .title3 : .body)
        self.weight = weight
    }

    func body(content: Content) -> some View { content.font(.system(size: size * scale, weight: weight)) }
}

extension View {
    /// Text of the design's size, which grows with what the person asked for.
    func sized(_ size: CGFloat, _ weight: Font.Weight = .regular) -> some View { modifier(Sized(size, weight)) }

    /// Several lines rather than an ellipsis: nothing that was signed is cut.
    func whole() -> some View { fixedSize(horizontal: false, vertical: true) }
}

extension ShapeStyle where Self == Color {
    static func tone(_ tone: Tone) -> Color { tone.color }
}
