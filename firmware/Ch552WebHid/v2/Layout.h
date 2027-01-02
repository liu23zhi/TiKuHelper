#ifndef CH552_LAYOUT_H
#define CH552_LAYOUT_H

#include <stdint.h>

/* Frozen CH552 BootLoader (Boot0) + OnlyA + Config v2 Flash map (14,336 B = 0x3800).
 * 0x3800..0x3FFF is WCH factory BootROM (read-only, 4-byte chip unique ID at 0x3FFC..0x3FFF).
 * Boot0 exposes a fixed ABI 1 LJMP service table at 0x0060..0x009F so OnlyA reuses Boot0's
 * Composite USB HID stack, Flash primitives, and DataFlash dual-slot engine. */
#define BOOT0_BASE       0x0000u
#define BOOT0_HDR_ADDR   0x0040u /* 32 B CXB0 self-describing header */
#define BOOT0_ABI_ADDR   0x0060u /* 64 B fixed ABI 1 LJMP service table */
#define BOOT0_CODE_BASE  0x0100u /* 6,400 B code window: 0x0100..0x19FF */
#define BOOT0_SIZE       0x1A00u /* 6,656 B: 0x0000..0x19FF */
#define BOOT0_BODY_OFF   0x0060u
#define BOOT0_BODY_LEN   (BOOT0_SIZE - BOOT0_BODY_OFF) /* 6,560 B */

#define ONLYA_BASE       0x1A00u
#define ONLYA_SIZE       0x1600u /* 5,632 B: 0x1A00..0x2FFF */
#define ONLYA_TRL_ADDR   0x2FE0u /* 32 B CXA1 trailer */
#define ONLYA_BODY_LEN   (ONLYA_TRL_ADDR - ONLYA_BASE) /* 5,600 B */

#define CFG_BASE         0x3000u
#define CFG_SIZE         0x0800u /* 2,048 B: 0x3000..0x37FF */
#define CFG_HDR_SIZE     16u
#define CFG_MAX_CMD      (CFG_SIZE - CFG_HDR_SIZE) /* 2,032 B */

/* Usage-limit wipe range: entire non-BootLoader flash (OnlyA + Config = 7,680 B). */
#define WIPE_START_ADDR  ONLYA_BASE
#define WIPE_END_ADDR    0x3800u

/* Boot0 self-upgrade temporary staging inside non-BootLoader flash:
 * 0x1A00..0x33FF (6,656 B) stages new Boot0; 0x3400..0x37FF (1,024 B) holds Boot0Copier. */
#define STAGE_BOOT0_BASE 0x1A00u
#define COPIER_BASE      0x3400u
#define COPIER_SIZE      0x0400u /* 1,024 B: 0x3400..0x37FF */
#define COPIER_TRL_ADDR  0x37E0u /* 32 B CXCP trailer */
#define COPIER_BODY_LEN  (COPIER_TRL_ADDR - COPIER_BASE) /* 992 B */
#define FACTORY_ISP      0x3800u

/* Single-word atomic 8051 LJMP flip at 0x0000:
 * [0x02, 0x01, 0x00, 0x00] = LJMP 0x0100; NOP (word 0x0000 = 0x0102)
 * [0x02, 0x34, 0x00, 0x00] = LJMP 0x3400; NOP (word 0x0000 = 0x3402) */
#define VEC_LJMP_BOOT0   0x0102u
#define VEC_LJMP_COPIER  0x3402u
#define VEC_WORD2_PAD    0x0000u

/* Fixed xRAM shared between Boot0 BIOS (0x0000..0x017F) and OnlyA (0x0180..0x03FF). */
#define XRAM_EP0_ADDR    0x0000u /* 10 B */
#define XRAM_EP1_ADDR    0x0010u /* 10 B */
#define XRAM_EP2_ADDR    0x0020u /* 128 B (RX +0, TX +64) */
#define XRAM_VRX_ADDR    0x00A0u /* 32 B vendor_rx */
#define XRAM_CTRL_ADDR   0x00C0u /* 68 B ctrl_buf */
#define XRAM_UID_ADDR    0x0104u /* 4 B usb_uid */
#define XRAM_PROD_ADDR   0x0108u /* 66 B usb_product */
#define XRAM_PMODE_ADDR  0x014Au /* 1 B usb_prod_mode (0=Boot0 Recovery, 1=OnlyA custom) */
#define XRAM_WIRE_ADDR   0x014Cu /* 32 B shared vendor wire report buffer */
#define XRAM_DFTMP_ADDR  0x016Cu /* 12 B shared DataFlash dual-slot buffer */
#define XRAM_ONLYA_BASE  0x0180u /* OnlyA private xRAM starts here (640 B available) */

/* Fixed Boot0 BIOS ABI 1 LJMP table slots (3 bytes per LJMP). */
#define BIOS_USB_INIT        0x0060u
#define BIOS_USB_POLL        0x0063u
#define BIOS_USB_RESET_SEEN  0x0066u
#define BIOS_USB_V_RECV      0x0069u
#define BIOS_USB_V_SEND      0x006Cu
#define BIOS_USB_V_IDLE      0x006Fu
#define BIOS_USB_K_IDLE      0x0072u
#define BIOS_USB_K_SEND      0x0075u
#define BIOS_USB_K_LEDS      0x0078u
#define BIOS_USB_K_HAS_LED   0x007Bu
#define BIOS_DATA_READ       0x007Eu
#define BIOS_DATA_WRITE      0x0081u
#define BIOS_CFG_WRITE       0x0084u
#define BIOS_DF_SELECT       0x0087u
#define BIOS_DF_COMMIT       0x008Au

/* DataFlash (128 B = 0x00..0x7F) non-overlapping map:
 *   0x00..0x17 (24 B): UsageCounter dual slots (12 B each; owned by OnlyA)
 *   0x18..0x2F (24 B): BootJournal dual slots (12 B each; shared Boot0 & OnlyA)
 *   0x30..0x73 (68 B): Dynamic UTF-16LE USB product name (4 B hdr + 64 B / 32 UTF-16 units)
 *   0x74..0x7F (12 B): Reserved */
#define DF_USAGE_BASE    0x00u
#define DF_JRN_BASE      0x18u
#define DF_SLOT_SIZE     12u
#define DF_NAME_BASE     0x30u
#define NAME_MAX_BYTES   64u

#define BOARD_CH552      0x52u
#define PROTOCOL_V3      0x30u
#define LAYOUT_ID        0x01u
#define BOOT0_VERSION    0x02u
#define BOOT0_ABI        0x01u
#define BOOT1_VERSION    0x01u
#define APP_VERSION      0x02u
#define COPIER_VERSION   0x01u
#define COMMIT_MARK      0xA55Au

/* Timing constants in 10 ms ticks. */
#define BOOT0_WINDOW_TICKS  250u  /* 2.5 s cold-boot recovery window */
#define TRIAL_LIMIT_TICKS   4500u /* 45.0 s trial confirmation window */
#define SESSION_IDLE_TICKS  1200u /* 12.0 s upload session timeout */

/* Config v2 constants. */
#define CFG_VERSION       2u
#define CFG_ACTION_URL    0u
#define CFG_ACTION_SCRIPT 1u
#define CFG_FMT_URL       0u
#define CFG_FMT_HTTP      1u
#define CFG_FMT_HTTPS     2u
#define CFG_FMT_CURL      3u
#define CFG_FMT_SHORT     4u
#define RUN_CMD_LIMIT     255u

/* Boot journal phases (BootJournal[2], handles trial AND usage-limit wipe). */
#define JRN_NONE          0u
#define JRN_PENDING       1u
#define JRN_TRIED         2u
#define JRN_CONFIRMED     3u
#define JRN_WIPE_PENDING  4u
#define JRN_WIPED         5u

/* Device roles reported in INFO[7] bits 0..1. */
#define ROLE_BOOT0        0u
#define ROLE_TRIAL        1u
#define ROLE_NORMAL       2u

/* INFO[7] status flags (bits 2..7). */
#define INFO_FLAG_APP_VALID    0x04u
#define INFO_FLAG_CFG_VALID    0x08u
#define INFO_FLAG_WIPED        0x10u
#define INFO_FLAG_WIPE_PENDING 0x20u
#define INFO_FLAG_STAGED_READY 0x40u
#define INFO_FLAG_ACTION_DONE  0x80u

/* Logical object IDs. */
#define OBJ_ONLYA         1u
#define OBJ_CONFIG        2u
#define OBJ_NAME          3u
#define OBJ_BOOT0_STAGE   4u
#define OBJ_BOOT0_COPIER  5u
#define OBJ_IDENTITY      6u

/* Protocol v3 opcodes. */
#define OP_INFO           1u
#define OP_HOLD           2u
#define OP_ENTER_BOOT0    3u
#define OP_BEGIN          4u
#define OP_DATA           5u
#define OP_COMMIT         6u
#define OP_CONFIRM_TRIAL  7u
#define OP_READ           8u
#define OP_CANCEL         9u
#define OP_START_APP      10u
#define OP_TRY_APP        11u
#define OP_APPLY_BOOT0    12u
#define OP_REBOOT         13u
#define OP_WIPE_DATA      14u

/* Protocol v3 status codes. */
#define ST_OK             0u
#define ST_FRAME          1u
#define ST_TARGET         2u
#define ST_ORDER          3u
#define ST_POWER          4u
#define ST_FLASH          5u
#define ST_CONTENT        6u
#define ST_SAME           7u
#define ST_INVALID        8u

/* Soft-reset reason codes stored in RESET_KEEP. */
#define RST_KEEP_HOLD_BOOT0  0x51u
#define RST_KEEP_WIPE_ALL    0x52u

#define DEFAULT_URL_TEXT "https://tiku.zelly.cn"

#endif
