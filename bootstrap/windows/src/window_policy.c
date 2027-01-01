#include "window_policy.h"

#include <string.h>

#ifdef _WIN32
#define WIN32_LEAN_AND_MEAN
#include <windows.h>

static HWND find_process_visible_window(void) {
    HWND console = GetConsoleWindow();
    if (console != NULL && IsWindow(console) && IsWindowVisible(console)) {
        return console;
    }
    return NULL;
}
#endif

int tiku_window_minimize_for_download(tiku_window_minimize_result_t *out) {
    tiku_window_minimize_result_t res;
    memset(&res, 0, sizeof(res));

#ifdef _WIN32
    {
        HWND hwnd = find_process_visible_window();
        if (hwnd != NULL) {
            int attempt;
            res.had_window = 1;
            /* Explicitly use standard SW_MINIMIZE (6), never SW_HIDE (0). */
            ShowWindow(hwnd, SW_MINIMIZE);
            for (attempt = 0; attempt < 15; attempt++) {
                res.is_iconic = IsIconic(hwnd) ? 1 : 0;
                res.is_visible = IsWindowVisible(hwnd) ? 1 : 0;
                if (res.is_iconic && res.is_visible) {
                    break;
                }
                Sleep(10);
            }
            if (out) {
                *out = res;
            }
            return (res.is_iconic && res.is_visible) ? 1 : 0;
        }
    }
#endif

    if (out) {
        *out = res;
    }
    return 1;
}
