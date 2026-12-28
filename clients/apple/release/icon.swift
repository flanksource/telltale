// Draws the iPhone app's icon, the ring of its requests: two groups that agreed.
//   swift clients/apple/release/icon.swift <output.png>
import AppKit
import ImageIO
import UniformTypeIdentifiers

let side = 1024
func color(_ hex: Int) -> CGColor {
    CGColor(srgbRed: CGFloat(hex >> 16 & 255) / 255, green: CGFloat(hex >> 8 & 255) / 255, blue: CGFloat(hex & 255) / 255, alpha: 1)
}
// Apple refuses an icon with transparency.
let context = CGContext(data: nil, width: side, height: side, bitsPerComponent: 8, bytesPerRow: 0,
                        space: CGColorSpace(name: CGColorSpace.sRGB)!, bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
context.setFillColor(color(0x131f3b))
context.fill(CGRect(x: 0, y: 0, width: side, height: side))
context.translateBy(x: 512, y: 512)
context.setLineWidth(104)
let parts = [(8.0, 83.0, 0x7fb0ff), (97.0, 172.0, 0x7fb0ff), (188.0, 352.0, 0xa9c8ff)]
for (from, to, hex) in parts {
    context.setStrokeColor(color(hex))
    context.addArc(center: .zero, radius: 290, startAngle: (90 - from) * .pi / 180, endAngle: (90 - to) * .pi / 180, clockwise: true)
    context.strokePath()
}
context.setFillColor(color(0xffffff))
context.fillEllipse(in: CGRect(x: -92, y: -92, width: 184, height: 184))

let file = URL(fileURLWithPath: CommandLine.arguments[1])
let destination = CGImageDestinationCreateWithURL(file as CFURL, UTType.png.identifier as CFString, 1, nil)!
CGImageDestinationAddImage(destination, context.makeImage()!, nil)
guard CGImageDestinationFinalize(destination) else { fatalError("\(file.path) was not written") }
