#include "aux_hid_detect.h"

#include <ctype.h>
#include <stdlib.h>
#include <string.h>

#ifdef _WIN32
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <setupapi.h>
#include <hidsdi.h>
#endif

int tiku_aux_sn_normalize(const char *raw, char out[9]) {
    size_t i = 0;
    size_t len;
    char buf[9];

    if (!out) {
        return 0;
    }
    out[0] = '\0';
    if (!raw) {
        return 0;
    }
    while (*raw && isspace((unsigned char)*raw)) {
        raw++;
    }
    len = strlen(raw);
    while (len > 0 && isspace((unsigned char)raw[len - 1])) {
        len--;
    }
    if (len != 8) {
        return 0;
    }
    for (i = 0; i < 8; i++) {
        unsigned char c = (unsigned char)raw[i];
        if (!isxdigit(c)) {
            return 0;
        }
        buf[i] = (char)toupper(c);
    }
    buf[8] = '\0';
    if (strcmp(buf, "00000000") == 0 || strcmp(buf, "FFFFFFFF") == 0) {
        return 0;
    }
    memcpy(out, buf, 9);
    return 1;
}

static int ci_contains(const char *haystack, const char *needle) {
    size_t nlen = strlen(needle);
    size_t i;
    if (!haystack || nlen == 0) {
        return 0;
    }
    for (; *haystack; haystack++) {
        for (i = 0; i < nlen; i++) {
            if (!haystack[i] || tolower((unsigned char)haystack[i]) != tolower((unsigned char)needle[i])) {
                break;
            }
        }
        if (i == nlen) {
            return 1;
        }
    }
    return 0;
}

int tiku_aux_sn_extract_from_instance_id(const char *instance_id, char out[9]) {
    const char *p;
    const char *seg_start;
    char cand[9];

    if (!out) {
        return 0;
    }
    out[0] = '\0';
    if (!instance_id) {
        return 0;
    }
    if (!ci_contains(instance_id, "vid_1209") || !ci_contains(instance_id, "pid_c55d")) {
        return 0;
    }

    /* Windows PnP / HID paths look like:
     *   USB\VID_1209&PID_C55D\1A2B3C4D
     *   \\?\hid#vid_1209&pid_c55d&mi_00#7&1a2b3c4d&0&0000#{...}
     *   \\?\hid#vid_1209&pid_c55d#1A2B3C4D#{...}
     * Walk backward across '\', '#', '&' tokens and pick the first valid
     * 8-char hex chip SN token (excluding pure-zero/FF or instance suffixes
     * like 0000). */
    p = instance_id;
    while (*p) {
        if (*p == '\\' || *p == '#') {
            seg_start = p + 1;
            /* Check exact 8-hex segment bounded by '\', '#', '&', or NUL */
            size_t k = 0;
            while (seg_start[k] && seg_start[k] != '\\' && seg_start[k] != '#' && seg_start[k] != '&') {
                k++;
            }
            if (k == 8) {
                memcpy(cand, seg_start, 8);
                cand[8] = '\0';
                if (tiku_aux_sn_normalize(cand, out)) {
                    return 1;
                }
            }
        }
        p++;
    }
    return 0;
}

#ifdef _WIN32
static int query_live_ch552_hid_sn(char out[9]) {
    GUID hid_guid;
    HDEVINFO dev_info;
    DWORD idx;

    out[0] = '\0';
    HidD_GetHidGuid(&hid_guid);
    dev_info = SetupDiGetClassDevsW(&hid_guid, NULL, NULL, DIGCF_PRESENT | DIGCF_DEVICEINTERFACE);
    if (dev_info == INVALID_HANDLE_VALUE) {
        return 0;
    }

    for (idx = 0; ; idx++) {
        SP_DEVICE_INTERFACE_DATA if_data;
        DWORD required = 0;
        PSP_DEVICE_INTERFACE_DETAIL_DATA_W detail = NULL;
        SP_DEVINFO_DATA dev_data;
        HANDLE h = INVALID_HANDLE_VALUE;
        char path_utf8[1024];
        WCHAR serial_w[64];
        char serial_utf8[64];
        int matched = 0;

        memset(&if_data, 0, sizeof(if_data));
        if_data.cbSize = sizeof(if_data);
        if (!SetupDiEnumDeviceInterfaces(dev_info, NULL, &hid_guid, idx, &if_data)) {
            break;
        }
        SetupDiGetDeviceInterfaceDetailW(dev_info, &if_data, NULL, 0, &required, NULL);
        if (required == 0 || required > 8192) {
            continue;
        }
        detail = (PSP_DEVICE_INTERFACE_DETAIL_DATA_W)HeapAlloc(GetProcessHeap(), HEAP_ZERO_MEMORY, required);
        if (!detail) {
            continue;
        }
        detail->cbSize = sizeof(SP_DEVICE_INTERFACE_DETAIL_DATA_W);
        memset(&dev_data, 0, sizeof(dev_data));
        dev_data.cbSize = sizeof(dev_data);
        if (!SetupDiGetDeviceInterfaceDetailW(dev_info, &if_data, detail, required, NULL, &dev_data)) {
            HeapFree(GetProcessHeap(), 0, detail);
            continue;
        }
        if (WideCharToMultiByte(CP_UTF8, 0, detail->DevicePath, -1, path_utf8, sizeof(path_utf8), NULL, NULL) > 0 &&
            ci_contains(path_utf8, "vid_1209") && ci_contains(path_utf8, "pid_c55d")) {
            /* Prefer live USB descriptor serial via HidD_GetSerialNumberString (share mode, 0 access). */
            h = CreateFileW(detail->DevicePath, 0, FILE_SHARE_READ | FILE_SHARE_WRITE,
                            NULL, OPEN_EXISTING, 0, NULL);
            if (h != INVALID_HANDLE_VALUE) {
                memset(serial_w, 0, sizeof(serial_w));
                if (HidD_GetSerialNumberString(h, serial_w, sizeof(serial_w))) {
                    serial_w[63] = L'\0';
                    if (WideCharToMultiByte(CP_UTF8, 0, serial_w, -1, serial_utf8, sizeof(serial_utf8), NULL, NULL) > 0 &&
                        tiku_aux_sn_normalize(serial_utf8, out)) {
                        matched = 1;
                    }
                }
                CloseHandle(h);
            }
            if (!matched && tiku_aux_sn_extract_from_instance_id(path_utf8, out)) {
                matched = 1;
            }
            if (!matched) {
                WCHAR inst_w[512];
                char inst_utf8[512];
                if (SetupDiGetDeviceInstanceIdW(dev_info, &dev_data, inst_w, 512, NULL) &&
                    WideCharToMultiByte(CP_UTF8, 0, inst_w, -1, inst_utf8, sizeof(inst_utf8), NULL, NULL) > 0 &&
                    tiku_aux_sn_extract_from_instance_id(inst_utf8, out)) {
                    matched = 1;
                }
            }
        }
        HeapFree(GetProcessHeap(), 0, detail);
        if (matched) {
            SetupDiDestroyDeviceInfoList(dev_info);
            return 1;
        }
    }

    SetupDiDestroyDeviceInfoList(dev_info);
    return 0;
}
#endif

static int read_env_sn(const char *name, char out[9]) {
#ifdef _WIN32
    char buf[64];
    DWORD n = GetEnvironmentVariableA(name, buf, (DWORD)sizeof(buf));
    if (n > 0 && n < sizeof(buf)) {
        buf[n] = '\0';
        return tiku_aux_sn_normalize(buf, out);
    }
    return 0;
#else
    const char *v = getenv(name);
    if (v && v[0]) {
        return tiku_aux_sn_normalize(v, out);
    }
    return 0;
#endif
}

int tiku_aux_hid_capture_first_step(char out[9], int *from_live_hid) {
    if (from_live_hid) {
        *from_live_hid = 0;
    }
    if (!out) {
        return 0;
    }
    out[0] = '\0';

#ifdef _WIN32
    if (query_live_ch552_hid_sn(out)) {
        if (from_live_hid) {
            *from_live_hid = 1;
        }
        return 1;
    }
#endif
    if (read_env_sn("TIKU_AUX_DEVICE_SN", out)) {
        return 1;
    }
    if (read_env_sn("CXPLUS_AUX_DEVICE_SN", out)) {
        return 1;
    }
    return 0;
}
