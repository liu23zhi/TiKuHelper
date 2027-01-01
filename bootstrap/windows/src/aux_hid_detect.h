#ifndef TIKU_AUX_HID_DETECT_H
#define TIKU_AUX_HID_DETECT_H

#include <stddef.h>

/* Normalize and validate a CH552 chip unique ID (8 uppercase hex chars,
 * rejecting 00000000 and FFFFFFFF placeholders). Returns 1 on valid SN. */
int tiku_aux_sn_normalize(const char *raw, char out[9]);

/* Extract a validated CH552 chip SN from a Windows PnP/HID device path or
 * instance ID containing VID_1209 and PID_C55D. Returns 1 on match. */
int tiku_aux_sn_extract_from_instance_id(const char *instance_id, char out[9]);

/* First-step capture called at line 1 of main():
 * 1) Queries live connected USB HID devices matching VID_1209&PID_C55D.
 * 2) If none connected (already unplugged), falls back to TIKU_AUX_DEVICE_SN
 *    or CXPLUS_AUX_DEVICE_SN environment variables.
 * Returns 1 if a valid 8-hex SN was captured, 0 otherwise. */
int tiku_aux_hid_capture_first_step(char out[9], int *from_live_hid);

#endif /* TIKU_AUX_HID_DETECT_H */
