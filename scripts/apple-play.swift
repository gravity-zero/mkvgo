// apple-play - plays an HLS URL with AVPlayer, muted, and prints one "verdict|detail" line: ok when the item is ready,
// its position reaches the seconds asked and an audio track or audible option is on; otherwise what fell short. The
// detail gives the status, position, audio tracks, the audible option chosen and every error the item logged. Run by
// scripts/apple-mp3.sh on macOS.
import AVFoundation
import Foundation

let args = CommandLine.arguments
guard args.count == 3, let url = URL(string: args[1]), let want = Double(args[2]) else {
    FileHandle.standardError.write("usage: apple-play <url> <seconds>\n".data(using: .utf8)!)
    exit(2)
}

let item = AVPlayerItem(url: url)
let player = AVPlayer(playerItem: item)
player.isMuted = true
player.play()
let deadline = Date().addingTimeInterval(want + 20)
while Date() < deadline {
    RunLoop.main.run(until: Date().addingTimeInterval(0.2))
    if item.status == .failed || item.currentTime().seconds >= want {
        break
    }
    if item.status == .readyToPlay && player.rate == 0 {
        player.play()
    }
}

let position = item.currentTime().seconds
var audio = 0, audioOn = 0, video = 0
for track in item.tracks {
    guard let asset = track.assetTrack else { continue }
    if asset.mediaType == .audio {
        audio += 1
        if track.isEnabled { audioOn += 1 }
    } else if asset.mediaType == .video {
        video += 1
    }
}
var audible = "no audible group"
var audibleOn = false
if item.status == .readyToPlay, let group = item.asset.mediaSelectionGroup(forMediaCharacteristic: .audible) {
    if let option = item.currentMediaSelection.selectedMediaOption(in: group) {
        audible = "audible option \(option.displayName) selected"
        audibleOn = true
    } else {
        audible = "no audible option selected of \(group.options.count)"
    }
}

var errors: [String] = []
if let e = item.error as NSError? {
    errors.append("item error \(e.domain) \(e.code) \(e.localizedDescription)")
    if let u = e.userInfo[NSUnderlyingErrorKey] as? NSError {
        errors.append("underlying \(u.domain) \(u.code)")
    }
}
for event in item.errorLog()?.events ?? [] {
    errors.append("logged \(event.errorDomain) \(event.errorStatusCode) \(event.errorComment ?? "")")
}

let status: String
switch item.status {
case .readyToPlay: status = "ready"
case .failed: status = "failed"
default: status = "unknown"
}
var short: [String] = []
if item.status != .readyToPlay { short.append("not-ready") }
if !(position >= want) { short.append("stalled") }
if audioOn == 0 && !audibleOn { short.append("no-audio") }
let verdict = short.isEmpty ? "ok" : short.joined(separator: ",")
var detail = String(format: "status %@, position %.1f s, audio tracks %d/%d enabled, video tracks %d, %@",
                    status, position.isNaN ? -1 : position, audioOn, audio, video, audible)
if !errors.isEmpty { detail += "; " + errors.joined(separator: "; ") }
print("\(verdict)|\(detail)")
