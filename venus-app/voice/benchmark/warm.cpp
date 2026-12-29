// Foreground Pi benchmark only. One model, independent utterances over stdio.
#include <whisper.h>
#include <sys/resource.h>
#include <chrono>
#include <cstdint>
#include <iostream>
#include <memory>
#include <string>
#include <vector>

using Clock = std::chrono::steady_clock;

static double cpu_ms() {
    timespec t{};
    clock_gettime(CLOCK_PROCESS_CPUTIME_ID, &t);
    return t.tv_sec * 1000.0 + t.tv_nsec / 1e6;
}

int main(int argc, char **argv) {
    if (argc != 2) return 1;
    whisper_log_set([](ggml_log_level, const char *, void *) {}, nullptr);
    auto setup = whisper_context_default_params();
    setup.use_gpu = false;
    const auto start = Clock::now();
    std::unique_ptr<whisper_context, decltype(&whisper_free)> ctx(
        whisper_init_from_file_with_params(argv[1], setup), whisper_free);
    if (!ctx) return 2;
    std::cout << std::chrono::duration<double, std::milli>(Clock::now() - start).count()
              << std::endl;

    // One ASCII header, followed by exactly n little-endian mono samples.
    int n, threads, window, beam;
    while (std::cin >> n >> threads >> window >> beam) {
        if (std::cin.get() != '\n' || n < 1 || n > 20 * WHISPER_SAMPLE_RATE ||
            threads < 1 || threads > 4 || window < 0 || window > whisper_n_audio_ctx(ctx.get()) ||
            (beam != 1 && beam != 5)) return 3;
        std::vector<int16_t> pcm(n);
        if (!std::cin.read(reinterpret_cast<char *>(pcm.data()), n * 2)) return 3;
        std::vector<float> audio(n);
        for (int i = 0; i < n; ++i) audio[i] = pcm[i] / 32768.f;

        auto p = whisper_full_default_params(beam == 1 ? WHISPER_SAMPLING_GREEDY
                                                       : WHISPER_SAMPLING_BEAM_SEARCH);
        p.n_threads = threads;
        p.language = "en";
        p.no_context = true;
        p.no_timestamps = true;
        p.print_progress = p.print_realtime = p.print_timestamps = false;
        p.audio_ctx = window;
        p.greedy.best_of = p.beam_search.beam_size = beam;
        if (beam == 1) p.temperature_inc = 0; // One deterministic decoding pass.

        const double before = cpu_ms();
        if (whisper_full(ctx.get(), p, audio.data(), n) != 0) return 4;
        const double cpu = cpu_ms() - before;
        std::string text;
        for (int i = 0; i < whisper_full_n_segments(ctx.get()); ++i)
            text += whisper_full_get_segment_text(ctx.get(), i);
        for (char &ch : text)
            if (static_cast<unsigned char>(ch) < 32) ch = ' ';
        rusage usage{};
        getrusage(RUSAGE_SELF, &usage);
        std::cout << cpu << '\t' << usage.ru_maxrss << '\t' << text << std::endl;
    }
}
