#include "libfarirt.h"
#include <string.h>

// Exercise the actual exported ABI independently of the Rust toolchain.
int fari_program(uintptr_t handle, uint16_t *input, int count) {
    char id[66] = {0};
    uint16_t output[4097] = {0};
    id[65] = '!';
    output[4096] = 1234;
    if (!count) return 9;
    if (input[0] == 1) {
        FariFailed(handle, 3, "first assertion");
        FariFailed(handle, 4, "second assertion");
        // A broken backend tries to send again and even claims success.
        if (FariSend(handle, 5, "late", "a", "say", input, count, NULL, id, output) != -1) {
            return 8;
        }
        return 0;
    }
    if (input[0] == 2) {
        FariSend(handle, 6, "bad", "a", "say", NULL, 1, NULL, id, output);
        FariFailed(handle, 7, "second assertion");
        return 0;
    }
    if (input[0] >= 3) {
        int n = input[0] == 3 ? 0 : input[0] == 4 ? 4097 : 1;
        output[0] = 16;
        FariServe(handle, 7, "/echo", output, n);
        return 0;
    }
    // Fill the full 4096-symbol receiving buffer across sixteen frames.
    uint16_t part[256];
    for (int i = 0; i < 16; i++) {
        for (int j = 0; j < 256; j++) part[j] = j % 2 ? i : 4;
        int n = FariSend(handle, 8, "part", "a", "part", part, 256, id, id, output);
        if (n != 256 || strlen(id) != 64 || id[65] != '!') return 2;
    }
    int n = FariSend(handle, 9, "song", "a", "end", NULL, 0, id, id, output);
    if (n != 4096 || output[4096] != 1234 || id[65] != '!') return 3;
    for (int j = 0; j < 4096; j++) {
        if (output[j] != (j % 2 ? j / 256 : 4)) return 4;
    }
    int result = FariServe(handle, 10, "/echo", output, n);
    memset(output, 0, sizeof(output));
    return result;
}

int main(int argc, char **argv) {
    char digest[] = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
    uint16_t defaults[] = {0};
    if (argc == 1) return FariRun(0, NULL, digest, NULL, 0);
    return FariRun(argc - 1, argv + 1, digest, defaults, 1);
}
