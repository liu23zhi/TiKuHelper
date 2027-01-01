/* Unified Composite USB HID driver (compiled once into Boot0, shared by OnlyA via ABI 1).
 * Uses ONLY register parameters (void / uint8_t / uint16_t in DPL:DPH) and fixed xRAM
 * addresses so calling from OnlyA never passes parameters through Boot0's DSEG! */
#include "UsbUnified.h"
#include "include/ch5xx.h"
#include "include/ch5xx_usb.h"

#define EP0_SIZE       8u
#define KBD_SIZE       8u
#define VENDOR_SIZE    32u
#define EP2_TX_OFF     64u

#ifndef HID_GET_PROTOCOL
#define HID_GET_PROTOCOL 0x03u
#endif
#ifndef HID_SET_PROTOCOL
#define HID_SET_PROTOCOL 0x0Bu
#endif

static const __code uint8_t kbd_report_desc[] = {
    0x05, 0x01, 0x09, 0x06, 0xA1, 0x01,
    0x05, 0x07, 0x19, 0xE0, 0x29, 0xE7, 0x15, 0x00, 0x25, 0x01,
    0x75, 0x01, 0x95, 0x08, 0x81, 0x02,
    0x95, 0x01, 0x75, 0x08, 0x81, 0x01,
    0x95, 0x05, 0x75, 0x01, 0x05, 0x08, 0x19, 0x01, 0x29, 0x05, 0x91, 0x02,
    0x95, 0x01, 0x75, 0x03, 0x91, 0x01,
    0x95, 0x06, 0x75, 0x08, 0x15, 0x00, 0x25, 0xE7,
    0x05, 0x07, 0x19, 0x00, 0x29, 0xE7, 0x81, 0x00,
    0xC0
};

static const __code uint8_t vendor_report_desc[] = {
    0x06, 0x52, 0xFF, 0x09, 0x02, 0xA1, 0x01,
    0x15, 0x00, 0x26, 0xFF, 0x00, 0x75, 0x08, 0x95, VENDOR_SIZE,
    0x09, 0x03, 0x81, 0x02, 0x09, 0x04, 0x91, 0x02, 0xC0
};

static const __code uint8_t device_desc[] = {
    18, 1, 0x10, 0x01, 0, 0, 0, EP0_SIZE,
    0x09, 0x12, 0x5D, 0xC5, 0x00, 0x03, 0, 1, 2, 1
};

static const __code uint8_t config_desc[] = {
    9, 2, 66, 0, 2, 1, 0, 0x80, 50,
    9, 4, 0, 0, 1, 3, 1, 1, 0,
    9, 0x21, 0x11, 0x01, 0, 1, 0x22, sizeof(kbd_report_desc), 0,
    7, 5, 0x81, 3, KBD_SIZE, 0, 1,
    9, 4, 1, 0, 2, 3, 0, 0, 0,
    9, 0x21, 0x11, 0x01, 0, 1, 0x22, sizeof(vendor_report_desc), 0,
    7, 5, 0x82, 3, VENDOR_SIZE, 0, 1,
    7, 5, 0x02, 3, VENDOR_SIZE, 0, 1
};

static const __code uint8_t lang_desc[] = { 4, 3, 9, 4 };
static const __code uint8_t boot0_product_desc[] = {
    30, 3, 'C',0,'H',0,'5',0,'5',0,'2',0,' ',0,
    'R',0,'e',0,'c',0,'o',0,'v',0,'e',0,'r',0,'y',0
};

/* Fixed xRAM layout (0x0000..0x016F): never overlaps OnlyA xRAM (0x0180..0x03FF). */
static __xdata __at(XRAM_EP0_ADDR)   volatile uint8_t ep0[EP0_SIZE + 2];
static __xdata __at(XRAM_EP1_ADDR)   volatile uint8_t ep1[KBD_SIZE + 2];
static __xdata __at(XRAM_EP2_ADDR)   volatile uint8_t ep2[128];
static __xdata __at(XRAM_VRX_ADDR)   uint8_t vendor_rx[VENDOR_SIZE];
static __xdata __at(XRAM_CTRL_ADDR)  uint8_t ctrl_buf[68];
__xdata __at(XRAM_UID_ADDR)          uint8_t usb_uid[4];
__xdata __at(XRAM_PROD_ADDR)         uint8_t usb_product[66];
__xdata __at(XRAM_PMODE_ADDR)        uint8_t usb_prod_mode;
__xdata __at(XRAM_WIRE_ADDR)         uint8_t usb_wire[32];

#ifdef __SDCC
/* Allocated by SDCC in Boot0 BSEG bytes 0x20..0x21 (<= 16 bits together with BIOS slocs).
 * OnlyA is linked with -Wl-bBSEG=0x10 --data-loc 0x24 so OnlyA BSEG lives at 0x22..0x23
 * and OnlyA DSEG starts at 0x24, 100% disjoint from Boot0 BIOS DSEG (0x08..0x1F) & BSEG (0x20..0x21). */
static __bit configured, reset_flag, v_rx_ready, v_tx_busy, v_halt_in, v_halt_out;
static __bit k_halt_in, k_tx_busy, k_has_led, need_zlp;
#define FLAG __bit
#else
#define FLAG uint8_t
static FLAG configured, reset_flag, v_rx_ready, v_tx_busy, v_halt_in, v_halt_out;
static FLAG k_halt_in, k_tx_busy, k_has_led, need_zlp;
#endif
static uint8_t k_leds, phase, pending_val, offset, remaining;
static const __code uint8_t *desc_ptr;

enum { PH_IDLE, PH_READ, PH_SET_ADDR, PH_SET_CFG, PH_WRITE_VENDOR, PH_COMMIT_VENDOR, PH_WRITE_LED };

static void update_ep1(void) {
    uint8_t ctrl = (uint8_t)(UEP1_CTRL & bUEP_T_TOG);
    if (k_halt_in) ctrl |= UEP_T_RES_STALL;
    else if (!configured || !k_tx_busy) ctrl |= UEP_T_RES_NAK;
    UEP1_CTRL = ctrl;
}

static void update_ep2(void) {
    uint8_t ctrl = (uint8_t)(UEP2_CTRL & (bUEP_R_TOG | bUEP_T_TOG));
    if (v_halt_out) ctrl |= UEP_R_RES_STALL;
    else if (!configured || v_rx_ready || phase == PH_WRITE_VENDOR || phase == PH_COMMIT_VENDOR)
        ctrl |= UEP_R_RES_NAK;
    if (v_halt_in) ctrl |= UEP_T_RES_STALL;
    else if (!configured || !v_tx_busy) ctrl |= UEP_T_RES_NAK;
    UEP2_CTRL = ctrl;
}

static void set_config(uint8_t val) {
    uint8_t i;
    configured = val ? 1 : 0;
    reset_flag = 1;
    v_rx_ready = v_tx_busy = v_halt_in = v_halt_out = k_halt_in = k_tx_busy = k_has_led = 0;
    k_leds = 0;
    UEP1_T_LEN = 0; UEP1_CTRL = UEP_T_RES_NAK;
    UEP2_T_LEN = 0; UEP2_CTRL = UEP_R_RES_NAK | UEP_T_RES_NAK;
    for (i = 0; i < KBD_SIZE; ++i) ep1[i] = 0;
    for (i = 0; i < VENDOR_SIZE; ++i) { vendor_rx[i] = 0; ep2[EP2_TX_OFF + i] = 0; }
    update_ep1();
    update_ep2();
}

static void ctrl_idle(void) {
    phase = PH_IDLE;
    UEP0_T_LEN = 0;
    UEP0_CTRL = UEP_R_RES_ACK | UEP_T_RES_NAK;
}

static void ctrl_stall(void) {
    phase = PH_IDLE;
    UEP0_CTRL = bUEP_R_TOG | bUEP_T_TOG | UEP_R_RES_STALL | UEP_T_RES_STALL;
    update_ep2();
}

static void next_ep0_pkt(void) {
    uint8_t n = remaining > EP0_SIZE ? EP0_SIZE : remaining;
    uint8_t i;
    if (!n) need_zlp = 0;
    for (i = 0; i < n; ++i, ++offset) ep0[i] = desc_ptr ? desc_ptr[offset] : ctrl_buf[offset];
    remaining = (uint8_t)(remaining - n);
    UEP0_T_LEN = n;
}

static void copy32(volatile __xdata uint8_t *dst, const volatile __xdata uint8_t *src) {
    uint8_t n = VENDOR_SIZE;
    do { *dst++ = *src++; } while (--n);
}

static uint8_t build_serial_desc(void) {
    static const __code char hex[] = "0123456789ABCDEF";
    __xdata uint8_t *p = ctrl_buf;
    uint8_t i;
    *p++ = 18; *p++ = 3;
    for (i = 0; i < 4u; ++i) {
        uint8_t x = usb_uid[i];
        *p++ = (uint8_t)hex[x >> 4]; *p++ = 0;
        *p++ = (uint8_t)hex[x & 15u]; *p++ = 0;
    }
    return 18u;
}

static uint8_t handle_in_setup(void) {
    uint8_t type = ep0[0], req = ep0[1], low = ep0[2], high = ep0[3], idx = ep0[4];
    desc_ptr = 0;
    if (req == USB_GET_DESCRIPTOR) {
        if (type == 0x80u && high == 3u) {
            if (!low) { desc_ptr = lang_desc; return sizeof(lang_desc); }
            if (low == 2u) return build_serial_desc();
            if (low != 1u) return 0;
            if (!usb_prod_mode) { desc_ptr = boot0_product_desc; return sizeof(boot0_product_desc); }
            {
                uint8_t sz = usb_product[0], i;
                if (sz < 4u || sz > 66u || (sz & 1u) || usb_product[1] != 3u) return 0;
                for (i = 0; i < sz; ++i) ctrl_buf[i] = usb_product[i];
                return sz;
            }
        }
        if (low | ep0[5]) return 0;
        if (type == 0x80u && !idx) {
            if (high == 1u) { desc_ptr = device_desc; return sizeof(device_desc); }
            if (high == 2u) { desc_ptr = config_desc; return sizeof(config_desc); }
        } else if (type == 0x81u && idx <= 1u) {
            if (high == 0x21u) { desc_ptr = config_desc + (idx ? 43u : 18u); return 9u; }
            if (high == 0x22u) {
                desc_ptr = idx ? vendor_report_desc : kbd_report_desc;
                return idx ? sizeof(vendor_report_desc) : sizeof(kbd_report_desc);
            }
        }
        return 0;
    }

    if (low | ep0[5]) return 0;
    ctrl_buf[0] = ctrl_buf[1] = 0;
    if (type == 0xA1u) {
        if (!configured || idx > 1u) return 0;
        if (req == HID_GET_IDLE && !high) return 1u;
        if (req == HID_GET_PROTOCOL && !high && !idx) { ctrl_buf[0] = 1u; return 1u; }
        if (req != HID_GET_REPORT) return 0;
        if (!idx && high == 1u) {
            uint8_t i;
            for (i = 0; i < KBD_SIZE; ++i) ctrl_buf[i] = ep1[i];
            return KBD_SIZE;
        }
        if (idx == 1u && (high == 1u || high == 2u)) {
            copy32(ctrl_buf, high == 1u ? (ep2 + EP2_TX_OFF) : vendor_rx);
            return VENDOR_SIZE;
        }
        return 0;
    }
    if (high) return 0;
    if (type == 0x82u) {
        uint8_t ep = (uint8_t)(idx & 0x7Fu);
        if (req || ep > 2u) return 0;
        if (ep == 1u) {
            if (!configured || !(idx & 0x80u)) return 0;
            ctrl_buf[0] = k_halt_in ? 1u : 0u;
        } else if (ep == 2u) {
            if (!configured) return 0;
            ctrl_buf[0] = (idx & 0x80u) ? (v_halt_in ? 1u : 0u) : (v_halt_out ? 1u : 0u);
        }
        return 2u;
    }
    if (type == 0x80u && !idx) {
        if (req == USB_GET_CONFIGURATION) { ctrl_buf[0] = configured ? 1u : 0u; return 1u; }
        return req == USB_GET_STATUS ? 2u : 0u;
    }
    if (type == 0x81u && configured && idx <= 1u) {
        return (req == USB_GET_INTERFACE) ? 1u : (req == USB_GET_STATUS ? 2u : 0u);
    }
    return 0;
}

static void handle_setup(void) {
    uint8_t type, req, low, high, idx, len;
    phase = PH_IDLE; update_ep2(); offset = 0;
    if (USB_RX_LEN != 8u) { ctrl_stall(); return; }
    type = ep0[0]; len = ep0[7] ? 255u : ep0[6];
    if (type & 0x80u) {
        uint8_t sz = handle_in_setup();
        if (!sz || !len) { ctrl_stall(); return; }
        phase = PH_READ;
        remaining = len < sz ? len : sz;
        need_zlp = (len > sz && !(sz % EP0_SIZE)) ? 1 : 0;
        next_ep0_pkt();
    } else {
        req = ep0[1]; low = ep0[2]; high = ep0[3]; idx = ep0[4];
        if (ep0[5]) goto reject;
        if (type == 0x21u && configured && idx <= 1u) {
            if ((req == HID_SET_IDLE || (req == HID_SET_PROTOCOL && !idx && !high)) && !len) {
            } else if (req == HID_SET_REPORT && !low && high == 2u) {
                if (!idx && len == 1u) {
                    phase = PH_WRITE_LED;
                    UEP0_CTRL = bUEP_T_TOG | bUEP_R_TOG | UEP_T_RES_NAK | UEP_R_RES_ACK;
                    return;
                }
                if (idx == 1u && len == VENDOR_SIZE) {
                    phase = PH_WRITE_VENDOR; update_ep2();
                    UEP0_CTRL = bUEP_T_TOG | bUEP_R_TOG | UEP_T_RES_NAK |
                                (v_rx_ready ? UEP_R_RES_NAK : UEP_R_RES_ACK);
                    return;
                }
                goto reject;
            } else goto reject;
        } else if (high | len) goto reject;
        else if (!type && !idx) {
            if (req == USB_SET_ADDRESS && low < 128u) phase = PH_SET_ADDR;
            else if (req == USB_SET_CONFIGURATION && low <= 1u) phase = PH_SET_CFG;
            else goto reject;
            pending_val = low;
        } else if (!configured || low) goto reject;
        else if (type == 1u && req == USB_SET_INTERFACE && idx <= 1u) {
        } else if (type == 2u && (req == USB_SET_FEATURE || req == USB_CLEAR_FEATURE)) {
            uint8_t ep = (uint8_t)(idx & 0x7Fu);
            FLAG st = (req == USB_SET_FEATURE) ? 1 : 0;
            if (ep == 1u && (idx & 0x80u)) {
                k_halt_in = st; if (!k_halt_in) UEP1_CTRL &= (uint8_t)~bUEP_T_TOG;
                update_ep1();
            } else if (ep == 2u) {
                if (idx & 0x80u) { v_halt_in = st; if (!v_halt_in) UEP2_CTRL &= (uint8_t)~bUEP_T_TOG; }
                else { v_halt_out = st; if (!v_halt_out) UEP2_CTRL &= (uint8_t)~bUEP_R_TOG; }
                update_ep2();
            } else goto reject;
        } else goto reject;
        UEP0_T_LEN = 0;
    }
    UEP0_CTRL = bUEP_T_TOG | bUEP_R_TOG;
    return;
reject:
    ctrl_stall();
}

static void handle_ep0_in(void) {
    if (phase == PH_READ) {
        if (remaining || need_zlp) { next_ep0_pkt(); UEP0_CTRL ^= bUEP_T_TOG; }
        else { UEP0_T_LEN = 0; UEP0_CTRL = bUEP_R_TOG | UEP_R_RES_ACK | UEP_T_RES_NAK; }
        return;
    }
    if (phase == PH_SET_ADDR) USB_DEV_AD = pending_val;
    if (phase == PH_SET_CFG) set_config(pending_val);
    if (phase == PH_COMMIT_VENDOR) { copy32(vendor_rx, ctrl_buf); v_rx_ready = 1; }
    ctrl_idle();
}

static void handle_ep0_out(void) {
    uint8_t i;
    if (phase == PH_WRITE_LED) {
        if (USB_RX_LEN >= 1u) { k_leds = ep0[0]; k_has_led = 1; }
        phase = PH_IDLE; UEP0_T_LEN = 0;
        UEP0_CTRL = bUEP_T_TOG | bUEP_R_TOG | UEP_R_RES_ACK | UEP_T_RES_ACK;
        return;
    }
    if (phase != PH_WRITE_VENDOR) {
        if (phase == PH_READ && !USB_RX_LEN) ctrl_idle();
        else ctrl_stall();
        return;
    }
    if (USB_RX_LEN != EP0_SIZE) { ctrl_stall(); return; }
    for (i = 0; i < EP0_SIZE; ++i) ctrl_buf[offset++] = ep0[i];
    UEP0_CTRL ^= bUEP_R_TOG;
    if (offset == VENDOR_SIZE) {
        phase = PH_COMMIT_VENDOR; UEP0_T_LEN = 0;
        UEP0_CTRL = bUEP_T_TOG | bUEP_R_TOG | UEP_R_RES_ACK | UEP_T_RES_ACK;
    }
}

void usb_poll(void) {
    if (UIF_BUS_RST) {
        USB_DEV_AD = 0; ctrl_idle(); set_config(0);
        UIF_TRANSFER = 0; UIF_BUS_RST = 0;
    } else if (UIF_TRANSFER) {
        switch (USB_INT_ST & (MASK_UIS_TOKEN | MASK_UIS_ENDP)) {
        case UIS_TOKEN_SETUP: handle_setup(); break;
        case UIS_TOKEN_IN: handle_ep0_in(); break;
        case UIS_TOKEN_OUT: if (U_TOG_OK) handle_ep0_out(); break;
        case UIS_TOKEN_IN | 1u:
            UEP1_CTRL ^= bUEP_T_TOG; k_tx_busy = 0; update_ep1(); break;
        case UIS_TOKEN_OUT | 2u:
            if (U_TOG_OK) {
                UEP2_CTRL ^= bUEP_R_TOG;
                if (USB_RX_LEN == VENDOR_SIZE && !v_rx_ready && configured) {
                    copy32(vendor_rx, ep2); v_rx_ready = 1;
                }
                update_ep2();
            }
            break;
        case UIS_TOKEN_IN | 2u:
            UEP2_CTRL ^= bUEP_T_TOG; v_tx_busy = 0; update_ep2(); break;
        }
        UIF_TRANSFER = 0;
    }
    if (UIF_SUSPEND) UIF_SUSPEND = 0;
}

void usb_init(void) {
    IE_USB = 0; USB_CTRL = 0; UDEV_CTRL = bUD_PD_DIS; USB_DEV_AD = 0;
    UEP0_DMA = XRAM_EP0_ADDR; UEP1_DMA = XRAM_EP1_ADDR; UEP2_DMA = XRAM_EP2_ADDR;
    UEP4_1_MOD = bUEP1_TX_EN; UEP2_3_MOD = bUEP2_RX_EN | bUEP2_TX_EN;
    ctrl_idle(); set_config(0);
    USB_INT_FG = 0x1F; USB_INT_EN = bUIE_BUS_RST | bUIE_TRANSFER | bUIE_SUSPEND;
    USB_CTRL = bUC_DEV_PU_EN | bUC_INT_BUSY | bUC_DMA_EN;
    UDEV_CTRL = bUD_PD_DIS | bUD_PORT_EN;
}

uint8_t usb_reset_seen(void) { uint8_t c = reset_flag ? 1u : 0u; reset_flag = 0; return c; }

uint8_t usb_vendor_receive_wire(void) {
    if (reset_flag || !v_rx_ready) return 0;
    copy32(usb_wire, vendor_rx);
    v_rx_ready = 0;
    if (phase == PH_WRITE_VENDOR) UEP0_CTRL &= (uint8_t)~MASK_UEP_R_RES;
    update_ep2();
    return 1;
}

uint8_t usb_vendor_idle(void) { return (configured && !reset_flag && !v_tx_busy) ? 1u : 0u; }

uint8_t usb_vendor_send_wire(void) {
    if (!usb_vendor_idle() || v_halt_in) return 0;
    copy32(ep2 + EP2_TX_OFF, usb_wire);
    UEP2_T_LEN = VENDOR_SIZE; v_tx_busy = 1; update_ep2();
    return 1;
}

uint8_t usb_kbd_idle(void) { return (configured && !reset_flag && !k_tx_busy && !k_halt_in) ? 1u : 0u; }

uint8_t usb_kbd_send_u16(uint16_t mod_usage) {
    uint8_t i;
    if (!usb_kbd_idle()) return 0;
    ep1[0] = (uint8_t)mod_usage;
    ep1[1] = 0;
    ep1[2] = (uint8_t)(mod_usage >> 8);
    for (i = 3u; i < 8u; ++i) ep1[i] = 0;
    UEP1_T_LEN = KBD_SIZE; k_tx_busy = 1; update_ep1();
    return 1;
}

uint8_t usb_kbd_leds(void) { return k_leds; }
uint8_t usb_kbd_has_led(void) { return k_has_led ? 1u : 0u; }
