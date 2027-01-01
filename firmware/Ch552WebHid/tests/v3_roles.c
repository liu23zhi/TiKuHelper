/* Isolate Boot0, OnlyA, and Boot0Copier static symbols into distinct host test entrypoints. */
#include <stdint.h>
#include <string.h>

#if defined(BUILD_ROLE_BOOT0)
#include "../v2/Boot0Main.c"
void test_boot0_start(uint8_t force_hold, uint8_t force_wipe) { boot0_start(force_hold, force_wipe); }
void test_boot0_tick(void) { boot0_tick(); }
void test_boot0_cmd(uint8_t io[32]) { memcpy(pkt, io, 32); boot0_command(); memcpy(io, pkt, 32); }
uint8_t test_boot0_next_act(void) { return next_act; }
void test_boot0_clear_act(void) { next_act = 0; }
#elif defined(BUILD_ROLE_ONLYA)
#include "../v2/OnlyAMain.c"
void test_onlya_start(void) { onlya_start(); }
void test_onlya_step_4ms(void) { onlya_step_4ms(); }
void test_onlya_tick_10ms(void) { onlya_tick_10ms(); }
void test_onlya_cmd(uint8_t io[32]) { memcpy(pkt, io, 32); onlya_command(); memcpy(io, pkt, 32); }
uint8_t test_onlya_next_act(void) { return next_act; }
void test_onlya_clear_act(void) { next_act = 0; }
uint8_t test_onlya_role(void) { return role; }
uint8_t test_onlya_app_running(void) { return app_running; }
uint8_t test_onlya_kbd_done(void) { return (k_flags & KF_DONE) ? 1u : 0u; }
#elif defined(BUILD_ROLE_COPIER)
#include "../v2/Boot0Copier.c"
uint8_t test_copier_run_once(void) { return copier_run_once(); }
#else
#error Define ROLE_BOOT0, ROLE_ONLYA, or ROLE_COPIER
#endif
