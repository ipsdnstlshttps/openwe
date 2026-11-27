import CoreGraphics
import Foundation

guard CGPreflightPostEventAccess() else {
    fputs("Quartz event posting isn’t authorized for this QA process.\n", stderr)
    exit(77)
}
let args = CommandLine.arguments
guard args.count == 4, let x = Double(args[2]), let y = Double(args[3]) else { exit(2) }
let point = CGPoint(x: x, y: y)
let previous = CGEvent(source: nil)?.location
func move(_ p: CGPoint) {
    CGEvent(mouseEventSource: nil, mouseType: .mouseMoved, mouseCursorPosition: p, mouseButton: .left)?
        .post(tap: .cghidEventTap)
}
move(point)
usleep(120_000)
let continuous = args[1] == "pixel"
for _ in 0..<3 {
    guard let event = CGEvent(scrollWheelEvent2Source: nil, units: continuous ? .pixel : .line,
                             wheelCount: 1, wheel1: continuous ? -48 : -1, wheel2: 0, wheel3: 0) else {
        exit(2)
    }
    event.location = point
    if continuous {
        event.setIntegerValueField(.scrollWheelEventIsContinuous, value: 1)
    }
    event.post(tap: .cghidEventTap)
    usleep(70_000)
}
usleep(250_000)
if let previous { move(previous) }
