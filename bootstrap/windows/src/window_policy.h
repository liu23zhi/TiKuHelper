#ifndef TIKU_WINDOW_POLICY_H
#define TIKU_WINDOW_POLICY_H

/* Standard Win32 SW_MINIMIZE = 6.
 * Window policy v1.1: NEVER use SW_HIDE or CREATE_NO_WINDOW; once any payload
 * or self-update download starts, minimize the visible window to the taskbar
 * while keeping IsWindowVisible(hwnd) == TRUE and IsIconic(hwnd) == TRUE. */
#define TIKU_SW_MINIMIZE 6

typedef struct tiku_window_minimize_result {
    int had_window;
    int is_iconic;
    int is_visible;
} tiku_window_minimize_result_t;

/* Minimize the current process's visible console/top-level window to the taskbar
 * upon starting a download. Returns 1 if policy is satisfied (either minimized
 * & still visible, or process has no visible window), 0 on policy violation. */
int tiku_window_minimize_for_download(tiku_window_minimize_result_t *out);

#endif /* TIKU_WINDOW_POLICY_H */
