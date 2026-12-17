#include "libfarirt.h"
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static int mode_is(const char *want) {
    const char *got = getenv("FARI_HOST_V2_MODE");
    return got != NULL && strcmp(got, want) == 0;
}

static void fill_words(uint16_t *dst, int n) {
    for (int i = 0; i < n; i++) {
        dst[i] = (uint16_t)(i % 16);
    }
}

int fari_program(uintptr_t handle, uint16_t *input, int count) {
    char id[66] = {0};
    uint16_t output[4097] = {0};
    id[65] = '!';

    if (mode_is("send_v2_overflow")) {
        uint16_t payload[4] = {1, 2, 3, 4};
        if (FariSendV2(handle, 5, "part", "a", "part", payload, 4, NULL, id, output, 4) != 4) {
            return 2;
        }
        // Output has 4 tokens; outCap=2 must be rejected.
        int n = FariSendV2(handle, 6, "end", "a", "end", NULL, 0, id, id, output, 2);
        return n == -1 ? 0 : 3;
    }

    if (count != 16) {
        return 4;
    }
    for (int i = 0; i < 16; i++) {
        if (input[i] != (uint16_t)(i % 16)) {
            return 5;
        }
    }
    // Send two frames via FariSendV2 (nibble pairs {4,1,4,2} spell "AB").
    uint16_t ascii_msg[4] = {4, 1, 4, 2};
    uint16_t out2[4] = {0};
    int n1 = FariSendV2(handle, 8, "part", "a", "part", ascii_msg, 4, NULL, id, out2, 4);
    if (n1 != 4 || strlen(id) != 64 || id[65] != '!') {
        return 6;
    }
    int n2 = FariSendV2(handle, 9, "song", "a", "end", NULL, 0, id, id, output, 4096);
    if (n2 != 4 || output[0] != 4 || output[1] != 1 || output[2] != 4 || output[3] != 2 || id[65] != '!') {
        return 7;
    }
    return FariServe(handle, 10, "/v2ok", output, n2);
}

static int actor_receive_v2(const fari_actor_input_v2 *in, fari_actor_output_v2 *out) {
    if (in == NULL || out == NULL || in->tokens == NULL || out->tokens == NULL || out->cap < 4096) {
        return 11;
    }
    if (strcmp((const char *)in->kind, "teach") == 0) {
        static const uint16_t yes_word[2] = {7, 8};
        static const uint16_t no_word[2] = {9, 10};
        const uint16_t *w = (in->index < 3) ? yes_word : no_word;
        out->tokens[0] = w[0];
        out->tokens[1] = w[1];
        out->count = 2;
        out->line = 21;
        memcpy(out->kind, "echo", 5);
        return 0;
    }
    if (in->count != 300) {
        return 12;
    }
    for (int i = 0; i < 300; i++) {
        if (in->tokens[i] != (uint16_t)(i % 16)) {
            return 13;
        }
    }
    if (in->previousCount != 0) {
        if (in->previousCount != 300 || in->previous == NULL) {
            return 14;
        }
        for (int i = 0; i < 300; i++) {
            if (in->previous[i] != (uint16_t)(i % 16)) {
                return 15;
            }
        }
    }
    if (in->count > out->cap) {
        return 16;
    }
    memcpy(out->tokens, in->tokens, (size_t)in->count * sizeof(uint16_t));
    out->count = in->count;
    out->line = 20;
    memcpy(out->kind, "echo", 5);
    return 0;
}

static int actor_start_pool(uintptr_t h) {
    uint16_t payload[300];
    uint16_t dst[4096];
    uint16_t yes_word[2] = {7, 8};
    uint16_t no_word[2] = {9, 10};
    fill_words(payload, 300);

    if (FariActorSpawn(h, "sender", "sender") != 0) return 20;
    if (FariActorSpawn(h, "solo", "echoer") != 0) return 21;
    if (FariActorSpawnPool(h, "choir", 4, "singer") != 0) return 22;

    if (FariActorSend(h, "sender", "solo", "t_solo", "say", "", payload, 300) != 0) return 23;
    int n = FariActorWaitV2(h, "t_solo", dst, 4096);
    if (n != 300) return 24;
    for (int i = 0; i < 300; i++) {
        if (dst[i] != payload[i]) return 25;
    }

    if (FariActorSend(h, "sender", "solo", "t_again", "say", "", payload, 300) != 0) return 26;
    if (FariActorWaitV2(h, "t_again", dst, 4096) != 300) return 27;

    if (FariActorSendGroup(h, "sender", "choir", "t_all", "say", "", payload, 300) != 0) return 28;
    int n_all = FariActorAwaitGroup(h, "t_all", "all", 5000, NULL, 0, dst, 4096);
    if (n_all != 300) return 29;
    if (FariActorReplied(h, "t_all") != 4 || FariActorMembers(h, "t_all") != 4) return 30;

    if (FariActorSendGroup(h, "sender", "choir", "t_any", "say", "", payload, 300) != 0) return 31;
    int n_any = FariActorAwaitGroup(h, "t_any", "any", 5000, NULL, 0, dst, 4096);
    if (n_any != 300) return 32;

    if (FariActorSendGroup(h, "sender", "choir", "t_cnt", "teach", "", yes_word, 2) != 0) return 33;
    int matched = FariActorAwaitGroup(h, "t_cnt", "count", 5000, yes_word, 2, NULL, 0);
    if (matched != 3) return 34;

    if (FariActorSendGroup(h, "sender", "choir", "t_tally", "teach", "", yes_word, 2) != 0) return 35;
    if (FariActorTally(h, "t_tally", 5000) != 4) return 36;
    if (FariActorTallyQuery(h, "t_tally", "cast", NULL, 0, 0) != 4) return 37;
    if (FariActorTallyQuery(h, "t_tally", "replied", NULL, 0, 0) != 4) return 38;
    if (FariActorTallyQuery(h, "t_tally", "members", NULL, 0, 0) != 4) return 39;
    if (FariActorTallyQuery(h, "t_tally", "count_word", yes_word, 2, 0) != 3) return 40;
    if (FariActorTallyQuery(h, "t_tally", "majority", yes_word, 2, 3) != 1) return 41;
    if (FariActorTallyQuery(h, "t_tally", "unanimous", yes_word, 2, 3) != 0) return 42;
    if (FariActorTallyQuery(h, "t_tally", "veto", no_word, 2, 0) != 1) return 43;
    return 0;
}

static int actor_start_wait_overflow(uintptr_t h) {
    uint16_t payload[300];
    uint16_t tiny[10];
    fill_words(payload, 300);
    if (FariActorSpawn(h, "sender", "sender") != 0) return 50;
    if (FariActorSpawn(h, "solo", "echoer") != 0) return 51;
    if (FariActorSend(h, "sender", "solo", "t_over", "say", "", payload, 300) != 0) return 52;
    // 300-token response into dstCap=10 must return -1.
    return FariActorWaitV2(h, "t_over", tiny, 10) == -1 ? 1 : 0;
}

static int actor_start_await_overflow(uintptr_t h) {
    uint16_t payload[300];
    uint16_t tiny[10];
    fill_words(payload, 300);
    if (FariActorSpawn(h, "sender", "sender") != 0) return 60;
    if (FariActorSpawnPool(h, "choir", 2, "singer") != 0) return 61;
    if (FariActorSendGroup(h, "sender", "choir", "t_over", "say", "", payload, 300) != 0) return 62;
    // 300-token group response into dstCap=10 must return -1.
    return FariActorAwaitGroup(h, "t_over", "all", 5000, NULL, 0, tiny, 10) == -1 ? 1 : 0;
}

int main(int argc, char **argv) {
    char digest[] = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
    uint16_t big300[300];
    fill_words(big300, 300);

    if (mode_is("run_v2_bad_version")) {
        return FariRunV2(0, NULL, digest, big300, 1, 2);
    }
    if (mode_is("run_v2_v0_overflow")) {
        return FariRunV2(argc - 1, argv + 1, digest, big300, 300, 0);
    }
    if (mode_is("run_v2_v1_defaults") || mode_is("send_v2_overflow")) {
        return FariRunV2(argc - 1, argv + 1, digest, big300, 16, 1);
    }
    if (mode_is("actors_v2_bad_in_size")) {
        return FariActorsV2(0, NULL, digest, "", 0, 1, actor_start_pool, actor_receive_v2, sizeof(fari_actor_input_v2) - 1, sizeof(fari_actor_output_v2));
    }
    if (mode_is("actors_v2_bad_out_size")) {
        return FariActorsV2(0, NULL, digest, "", 0, 1, actor_start_pool, actor_receive_v2, sizeof(fari_actor_input_v2), sizeof(fari_actor_output_v2) - 1);
    }
    if (mode_is("actors_v2_bad_version")) {
        return FariActorsV2(0, NULL, digest, "", 0, 2, actor_start_pool, actor_receive_v2, sizeof(fari_actor_input_v2), sizeof(fari_actor_output_v2));
    }
    if (mode_is("actors_v2_wait_overflow")) {
        return FariActorsV2(argc - 1, argv + 1, digest, "", 0, 1, actor_start_wait_overflow, actor_receive_v2, sizeof(fari_actor_input_v2), sizeof(fari_actor_output_v2));
    }
    if (mode_is("actors_v2_await_overflow")) {
        return FariActorsV2(argc - 1, argv + 1, digest, "", 0, 1, actor_start_await_overflow, actor_receive_v2, sizeof(fari_actor_input_v2), sizeof(fari_actor_output_v2));
    }
    if (mode_is("actors_v2_pool")) {
        return FariActorsV2(argc - 1, argv + 1, digest, "", 0, 1, actor_start_pool, actor_receive_v2, sizeof(fari_actor_input_v2), sizeof(fari_actor_output_v2));
    }
    fprintf(stderr, "unknown FARI_HOST_V2_MODE\n");
    return 99;
}
