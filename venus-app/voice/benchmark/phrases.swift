// Mac only. Render a fixed set of commands into memory, never to the speaker.
import AVFoundation
import Foundation

let synth = AVSpeechSynthesizer()
let phrases = CommandLine.arguments.contains("--gemini") ? [
    "Hey Venus.", "What is the capital of France?", "What river flows through it?"
] : CommandLine.arguments.contains("--handsfree") ? [
    "Hey Venus.", "Turn on the kitchen lights.", "Set a timer for seven minutes."
] : [
    "Turn on the kitchen lights.",
    "Set a timer for seven minutes.",
    "What is the weather like tomorrow?",
    "Please turn off the bedroom fan.",
    "Dim the living room lights to fifty percent.",
    "Remind me to take the laundry out after dinner."
]

for (index, text) in phrases.enumerated() {
    let utterance = AVSpeechUtterance(string: text)
    utterance.voice = AVSpeechSynthesisVoice(language: "en-US")
    utterance.rate = index.isMultiple(of: 2) ? 0.44 : 0.51
    var data = Data()
    var rate = 0
    var done = false
    synth.write(utterance) { buffer in
        guard let pcm = buffer as? AVAudioPCMBuffer else { return }
        if pcm.frameLength == 0 {
            done = true
        } else if let samples = pcm.floatChannelData {
            rate = Int(pcm.format.sampleRate)
            data.append(Data(bytes: samples[0], count: Int(pcm.frameLength) * 4))
        }
    }
    let deadline = Date(timeIntervalSinceNow: 15)
    while !done && Date() < deadline {
        RunLoop.current.run(until: Date(timeIntervalSinceNow: 0.02))
    }
    guard done, !data.isEmpty else { exit(1) }
    print("\(text)\t\(rate)\t\(data.base64EncodedString())")
}
