// Draws the images shipped with AgentRelay into the directory given as the
// only argument (scripts/make-assets.sh compiles and runs it):
//
//   AppIcon.iconset/icon_<n>x<n>[@2x].png  the app icon at every .iconset size
//   agentrelay-240.png                      DingTalk robot icon: 240×240, square
//                                           corners, opaque (the console asks for
//                                           JPG/PNG, at least 240×240, 1:1, no
//                                           rounded corners, under 2 MB)
//   agentrelay-preview.png                  DingTalk robot message preview,
//                                           1280×800 (no size requirement found
//                                           in the console or its docs)
//
// Everything is drawn from code in sRGB, so any Mac with the Xcode command
// line tools can regenerate the same images.
import AppKit

func color(_ hex: UInt32, _ alpha: CGFloat = 1) -> NSColor {
	NSColor(srgbRed: CGFloat((hex >> 16) & 0xff) / 255, green: CGFloat((hex >> 8) & 0xff) / 255,
		blue: CGFloat(hex & 0xff) / 255, alpha: alpha)
}

let indigo = color(0x6366F1)  // background gradient, top
let deepIndigo = color(0x4338CA)  // background gradient, bottom; also the prompt's ink

/// render draws into a width×height sRGB bitmap (origin at the bottom left).
func render(_ width: Int, _ height: Int, opaque: Bool, _ draw: (CGRect) -> Void) -> CGImage {
	let info = opaque ? CGImageAlphaInfo.noneSkipLast : CGImageAlphaInfo.premultipliedLast
	guard let space = CGColorSpace(name: CGColorSpace.sRGB),
		let cg = CGContext(data: nil, width: width, height: height, bitsPerComponent: 8, bytesPerRow: 0,
			space: space, bitmapInfo: info.rawValue)
	else { fatalError("no bitmap context") }
	NSGraphicsContext.saveGraphicsState()
	NSGraphicsContext.current = NSGraphicsContext(cgContext: cg, flipped: false)
	draw(CGRect(x: 0, y: 0, width: width, height: height))
	NSGraphicsContext.restoreGraphicsState()
	guard let image = cg.makeImage() else { fatalError("no image") }
	return image
}

func writePNG(_ image: CGImage, _ path: String) {
	let url = URL(fileURLWithPath: path) as CFURL
	guard let dest = CGImageDestinationCreateWithURL(url, "public.png" as CFString, 1, nil) else {
		fatalError("cannot write \(path)")
	}
	CGImageDestinationAddImage(dest, image, nil)
	if !CGImageDestinationFinalize(dest) { fatalError("cannot write \(path)") }
}

/// mark draws the white chat bubble with a ">_" prompt inside the square r.
func mark(in r: CGRect) {
	let s = r.width
	func p(_ x: CGFloat, _ y: CGFloat) -> NSPoint { NSPoint(x: r.minX + x * s, y: r.minY + y * s) }
	NSColor.white.setFill()
	NSBezierPath(roundedRect: NSRect(x: r.minX + 0.2 * s, y: r.minY + 0.3 * s, width: 0.6 * s, height: 0.42 * s),
		xRadius: 0.11 * s, yRadius: 0.11 * s).fill()
	let tail = NSBezierPath()
	tail.move(to: p(0.30, 0.34))
	tail.line(to: p(0.26, 0.19))
	tail.line(to: p(0.45, 0.32))
	tail.close()
	tail.fill()
	deepIndigo.setStroke()
	let prompt = NSBezierPath()
	prompt.move(to: p(0.35, 0.585))
	prompt.line(to: p(0.455, 0.51))
	prompt.line(to: p(0.35, 0.435))
	prompt.move(to: p(0.53, 0.435))
	prompt.line(to: p(0.65, 0.435))
	prompt.lineWidth = 0.06 * s
	prompt.lineCapStyle = .round
	prompt.lineJoinStyle = .round
	prompt.stroke()
}

func gradient(_ path: NSBezierPath) {
	NSGradient(starting: indigo, ending: deepIndigo)!.draw(in: path, angle: -90)
}

/// appIcon follows the macOS icon grid: an 824/1024 rounded square with a
/// soft shadow on a transparent canvas.
func appIcon(in r: CGRect) {
	let n = r.width
	let body = r.insetBy(dx: n * 100 / 1024, dy: n * 100 / 1024)
	let shape = NSBezierPath(roundedRect: body, xRadius: n * 185.4 / 1024, yRadius: n * 185.4 / 1024)
	NSGraphicsContext.saveGraphicsState()
	let shadow = NSShadow()
	shadow.shadowOffset = NSSize(width: 0, height: -n * 10 / 1024)
	shadow.shadowBlurRadius = n * 20 / 1024
	shadow.shadowColor = color(0x000000, 0.28)
	shadow.set()
	deepIndigo.setFill()
	shape.fill()
	NSGraphicsContext.restoreGraphicsState()
	gradient(shape)
	mark(in: body)
}

/// text draws s in the box whose top left corner is (x, top), wrapping at
/// width, and returns the y of the box's bottom.
@discardableResult
func text(_ s: String, x: CGFloat, top: CGFloat, width: CGFloat, size: CGFloat,
	weight: NSFont.Weight = .regular, color c: NSColor, lineSpacing: CGFloat = 0) -> CGFloat {
	let style = NSMutableParagraphStyle()
	style.lineSpacing = lineSpacing
	let str = NSAttributedString(string: s, attributes: [
		.font: NSFont.systemFont(ofSize: size, weight: weight), .foregroundColor: c, .paragraphStyle: style,
	])
	let h = ceil(str.boundingRect(with: NSSize(width: width, height: 10_000), options: [.usesLineFragmentOrigin]).height)
	str.draw(with: NSRect(x: x, y: top - h, width: width, height: h), options: [.usesLineFragmentOrigin])
	return top - h
}

func roundRect(_ r: NSRect, _ radius: CGFloat, fill: NSColor, stroke: NSColor? = nil, shadow: Bool = false) {
	let path = NSBezierPath(roundedRect: r, xRadius: radius, yRadius: radius)
	NSGraphicsContext.saveGraphicsState()
	if shadow {
		let sh = NSShadow()
		sh.shadowOffset = NSSize(width: 0, height: -8)
		sh.shadowBlurRadius = 28
		sh.shadowColor = color(0x1F2A5A, 0.16)
		sh.set()
	}
	fill.setFill()
	path.fill()
	NSGraphicsContext.restoreGraphicsState()
	if let stroke = stroke {
		stroke.setStroke()
		path.lineWidth = 2
		path.stroke()
	}
}

/// preview is the DingTalk message preview: what the robot is for, and a
/// private chat with one task and its result card.
func preview(in r: CGRect) {
	color(0xF4F5FB).setFill()
	r.fill()
	let ink = color(0x111827), grey = color(0x4B5563), light = color(0x9CA3AF)

	appIcon(in: CGRect(x: 72, y: r.height - 72 - 200, width: 200, height: 200))
	var y = text("AgentRelay", x: 96, top: 500, width: 480, size: 64, weight: .semibold, color: ink)
	y = text("在钉钉私聊里，给你的 Mac 派任务", x: 96, top: y - 16, width: 500, size: 30, color: grey)
	text("· AI 在副本里改文件、跑测试\n· 要紧的动作先问你\n· 做完发卡片，你来决定放回", x: 96, top: y - 40, width: 500,
		size: 26, color: color(0x374151), lineSpacing: 14)

	let panel = NSRect(x: 640, y: 80, width: 560, height: 640)
	roundRect(panel, 32, fill: .white, shadow: true)
	text("AgentRelay", x: panel.minX + 32, top: panel.maxY - 28, width: 300, size: 24, weight: .semibold, color: ink)
	color(0xE5E7EB).setFill()
	NSRect(x: panel.minX, y: panel.maxY - 80, width: panel.width, height: 2).fill()

	// The owner's message, right aligned.
	let ask = NSRect(x: panel.maxX - 32 - 372, y: panel.maxY - 196, width: 372, height: 80)
	roundRect(ask, 20, fill: color(0x1677FF))
	text("把这周的周报整理成表格", x: ask.minX + 28, top: ask.maxY - 22, width: ask.width - 56, size: 26, color: .white)

	// The result card, left aligned.
	let card = NSRect(x: panel.minX + 32, y: panel.minY + 40, width: panel.width - 104, height: 340)
	roundRect(card, 20, fill: .white, stroke: color(0xE5E7EB))
	color(0x22C55E).setFill()
	NSBezierPath(ovalIn: NSRect(x: card.minX + 28, y: card.maxY - 56, width: 16, height: 16)).fill()
	var cy = text("#12 做完了", x: card.minX + 56, top: card.maxY - 30, width: card.width - 84, size: 28,
		weight: .semibold, color: ink)
	cy = text("已整理成表格，按项目分了三组。", x: card.minX + 28, top: cy - 18, width: card.width - 56, size: 23, color: ink)
	cy = text("改了 1 个文件：周报/12月第1周.md", x: card.minX + 28, top: cy - 14, width: card.width - 56, size: 23, color: grey)
	cy = text("改动在副本里。长按这张卡片回复「放回」，才会写回你的文件夹。", x: card.minX + 28, top: cy - 20,
		width: card.width - 56, size: 21, color: grey, lineSpacing: 6)
	text("用时 1 分 52 秒", x: card.minX + 28, top: card.minY + 46, width: card.width - 56, size: 18, color: light)
}

let args = CommandLine.arguments
guard args.count == 2 else {
	FileHandle.standardError.write("usage: draw-assets <output directory>\n".data(using: .utf8)!)
	exit(2)
}
let out = args[1]
let iconset = out + "/AppIcon.iconset"
try FileManager.default.createDirectory(atPath: iconset, withIntermediateDirectories: true)
for n in [16, 32, 128, 256, 512] {
	writePNG(render(n, n, opaque: false, appIcon), "\(iconset)/icon_\(n)x\(n).png")
	writePNG(render(2 * n, 2 * n, opaque: false, appIcon), "\(iconset)/icon_\(n)x\(n)@2x.png")
}
writePNG(render(240, 240, opaque: true) { r in
	gradient(NSBezierPath(rect: r))
	mark(in: r)
}, out + "/agentrelay-240.png")
writePNG(render(1280, 800, opaque: true, preview), out + "/agentrelay-preview.png")
