#include "Usb.h"
#include "include/ch5xx.h"
#include "include/ch5xx_usb.h"

#define EP0_SIZE 8
#define REPORT_SIZE 32
#define EP1_BASE 16
#define TX_BASE 64

// Full speed, one non-boot HID interface, no report IDs or feature reports.
static const __code uint8_t device_desc[] = {
    18, 1, 0x10, 0x01, 0, 0, 0, EP0_SIZE,
    0x09, 0x12, 0x5D, 0xC5, 0x10, 0x02, 0, 1, 2, 1
};
static const __code uint8_t report_desc[] = {
    0x06, 0x52, 0xFF, 0x09, 2, 0xA1, 1, // Vendor 0xFF52, v2 maintenance, not the v1 heartbeat interface
    0x15, 0, 0x26, 0xFF, 0, 0x75, 8, 0x95, REPORT_SIZE,
    0x09, 3, 0x81, 2, 0x09, 4, 0x91, 2, 0xC0
};
static const __code uint8_t config_desc[] = {
    9, 2, 41, 0, 1, 1, 0, 0x80, 50,
    9, 4, 0, 0, 2, 3, 0, 0, 0,
    9, 0x21, 0x11, 0x01, 0, 1, 0x22, sizeof(report_desc), 0,
    7, 5, 0x81, 3, REPORT_SIZE, 0, 1,
    7, 5, 0x01, 3, REPORT_SIZE, 0, 1
};
static const __code uint8_t lang_desc[] = {4, 3, 9, 4};
#ifdef BOOT0
static const __code uint8_t product_desc[] = {
    30, 3, 'C', 0, 'H', 0, '5', 0, '5', 0, '2', 0, ' ', 0,
    'R', 0, 'e', 0, 'c', 0, 'o', 0, 'v', 0, 'e', 0, 'r', 0, 'y', 0
};
#endif

// CH552 DMA needs room for two trailing bytes on short receives. With both
// EP1 directions enabled, TX always starts 64 bytes after RX.
static __xdata __at(0) volatile uint8_t ep0[EP0_SIZE + 2];
static __xdata __at(EP1_BASE) volatile uint8_t ep1[128];
static __xdata uint8_t received[REPORT_SIZE];
#ifdef BOOT0
static __xdata uint8_t control_data[REPORT_SIZE];
#else
static __xdata uint8_t control_data[66];
#endif
#ifdef __SDCC
#define FLAG __bit
#else
#define FLAG uint8_t
#endif
static FLAG configured, reset_pending, rx_ready, tx_busy, halt_in, halt_out;

enum { IDLE, READ_DATA, SET_ADDRESS, SET_CONFIG, WRITE_REPORT, COMMIT_REPORT };
static uint8_t phase;
static uint8_t pending_value, offset, remaining;
static FLAG need_zlp;
static const __code uint8_t *descriptor;

// With bUC_INT_BUSY set, the controller NAKs while a transfer awaits polling.
// Toggle bits are software-owned and advance only for a completed packet.
static void update_ep1(void) {
    uint8_t ctrl = UEP1_CTRL & (bUEP_R_TOG | bUEP_T_TOG);
    if (halt_out) ctrl |= UEP_R_RES_STALL;
    else if (!configured || rx_ready || phase == WRITE_REPORT || phase == COMMIT_REPORT)
        ctrl |= UEP_R_RES_NAK;
    if (halt_in) ctrl |= UEP_T_RES_STALL;
    else if (!configured || !tx_busy) ctrl |= UEP_T_RES_NAK;
    UEP1_CTRL = ctrl;
}

static void configure(uint8_t value) {
    configured = value;
    reset_pending = 1;
    rx_ready = tx_busy = halt_in = halt_out = 0;
    UEP1_T_LEN = 0;
    UEP1_CTRL = UEP_R_RES_NAK | UEP_T_RES_NAK;
    for (uint8_t i = 0; i < REPORT_SIZE; ++i) {
        received[i] = 0;
        ep1[TX_BASE + i] = 0;
    }
    update_ep1();
}

static void control_idle(void) {
    phase = IDLE;
    UEP0_T_LEN = 0;
    UEP0_CTRL = UEP_R_RES_ACK | UEP_T_RES_NAK;
}

static void stall(void) {
    phase = IDLE;
    UEP0_CTRL = bUEP_R_TOG | bUEP_T_TOG | UEP_R_RES_STALL | UEP_T_RES_STALL;
    update_ep1();
}

static void next_packet(void) {
    uint8_t n = remaining > EP0_SIZE ? EP0_SIZE : remaining;
    if (!n) need_zlp = 0;
    for (uint8_t i = 0; i < n; ++i, ++offset)
        ep0[i] = descriptor ? descriptor[offset] : control_data[offset];
    remaining -= n;
    UEP0_T_LEN = n;
}

// Most standard requests have wLength <= 66. A larger request just truncates
// to the descriptor size. Validate the full length for OUT transfers.
#define TYPE   ep0[0]
#define REQ    ep0[1]
#define LOW    ep0[2]
#define HIGH   ep0[3]
#define INDEX  ep0[4]

static void copy_report(volatile __xdata uint8_t *out, const volatile __xdata uint8_t *in) {
    uint8_t count = REPORT_SIZE;
    do { *out++ = *in++; } while (--count);
}

static uint8_t serial_descriptor(void) {
    static const __code char hex[] = "0123456789ABCDEF";
    __xdata uint8_t *dst = control_data;
    *dst++ = 18;
    *dst++ = 3;
    for (uint8_t i = 0; i < 4; ++i) {
        uint8_t x = uid[i];
        *dst++ = hex[x >> 4];
        *dst++ = 0;
        *dst++ = hex[x & 15];
        *dst++ = 0;
    }
    return 18;
}

static uint8_t read_request(void) {
    uint8_t type = TYPE, req = REQ, low = LOW, high = HIGH, index = INDEX;
    descriptor = 0;
    if (req == USB_GET_DESCRIPTOR) {
        if (type == 0x80 && high == 3) {
            if (!low) {
                descriptor = lang_desc;
                return sizeof(lang_desc);
            }
            if (low == 2) return serial_descriptor();
            if (low != 1) return 0;
#ifdef BOOT0
            descriptor = product_desc;
            return sizeof(product_desc);
#else
            uint8_t size = product[0];
            if (size < 4 || size > sizeof(product) || (size & 1) || product[1] != 3)
                return 0;
            for (uint8_t i = 0; i < size; ++i) control_data[i] = product[i];
            return size;
#endif
        }
        if (low | index | ep0[5]) return 0;
        if (type == 0x80) {
            if (high == 1) {
                descriptor = device_desc;
                return sizeof(device_desc);
            }
            if (high == 2) {
                descriptor = config_desc;
                return sizeof(config_desc);
            }
        } else if (type == 0x81) {
            if (high == 0x21) {
                descriptor = config_desc + 18;
                return 9;
            }
            if (high == 0x22) {
                descriptor = report_desc;
                return sizeof(report_desc);
            }
        }
        return 0;
    }

    if (low | ep0[5]) return 0;
    control_data[0] = control_data[1] = 0;
    if (type == 0xa1) {
        if (!configured || index) return 0;
        if (req == HID_GET_IDLE && !high) return 1;
        if (req != HID_GET_REPORT) return 0;
        if (high == 1) copy_report(control_data, ep1 + TX_BASE);
        else if (high == 2) copy_report(control_data, received);
        else return 0;
        return REPORT_SIZE;
    }
    if (high) return 0;
    if (type == 0x82) {
        if (req || (index & 0x7f) > 1) return 0;
        if (index & 1) {
            if (!configured) return 0;
            if (index & 0x80) control_data[0] = halt_in;
            else control_data[0] = halt_out;
        }
        return 2;
    }
    if (index) return 0;
    if (type == 0x80) {
        if (req == USB_GET_CONFIGURATION) {
            control_data[0] = configured;
            return 1;
        }
    } else if (type == 0x81 && configured) {
        if (req == USB_GET_INTERFACE) return 1;
    } else return 0;
    return req == USB_GET_STATUS ? 2 : 0;
}

static void control_setup(void) {
    uint8_t type, req, low, high, index, length;
    phase = IDLE; // A SETUP always supersedes a pending EP0 transfer.
    update_ep1();
    offset = 0;
    if (USB_RX_LEN != 8) {
        stall();
        return;
    }
    type = TYPE;
    length = ep0[7] ? 255 : ep0[6];
    if (type & 0x80) {
        uint8_t size = read_request();
        if (!size || !length) {
            stall();
            return;
        }
        phase = READ_DATA;
        remaining = length < size ? length : size;
        need_zlp = length > size && !(size % EP0_SIZE);
        next_packet();
    } else {
        req = REQ;
        high = HIGH;
        low = LOW;
        index = INDEX;
        if (ep0[5]) goto reject;
        if (type == 0x21 && configured && !low && !index) {
            if (req == HID_SET_REPORT && high == 2 && length == REPORT_SIZE) {
                phase = WRITE_REPORT;
                update_ep1();
                // Interrupt OUT and control SET_REPORT share a mailbox.
                UEP0_CTRL = bUEP_T_TOG | bUEP_R_TOG | UEP_T_RES_NAK |
                            (rx_ready ? UEP_R_RES_NAK : UEP_R_RES_ACK);
                return;
            }
            if (req != HID_SET_IDLE || length) goto reject;
        } else if (high | length) goto reject;
        else if (!type && !index) {
            if (req == USB_SET_ADDRESS && low < 128) phase = SET_ADDRESS;
            else if (req == USB_SET_CONFIGURATION && low <= 1) phase = SET_CONFIG;
            else goto reject;
            pending_value = low;
        } else if (!configured || low) goto reject;
        else if (type == 1 && req == USB_SET_INTERFACE && !index) {
            phase = SET_CONFIG;
            pending_value = 1;
        } else if (type == 2 && (index & 0x7f) == 1 &&
                   (req == USB_SET_FEATURE || req == USB_CLEAR_FEATURE)) {
            if (index & 0x80) {
                halt_in = req == USB_SET_FEATURE;
                if (!halt_in) UEP1_CTRL &= ~bUEP_T_TOG;
            } else {
                halt_out = req == USB_SET_FEATURE;
                if (!halt_out) UEP1_CTRL &= ~bUEP_R_TOG;
            }
            update_ep1();
        } else goto reject;
        UEP0_T_LEN = 0;
    }
    UEP0_CTRL = bUEP_T_TOG | bUEP_R_TOG;
    return;
reject:
    stall();
}

static void control_in(void) {
    if (phase == READ_DATA) {
        if (remaining || need_zlp) {
            next_packet();
            UEP0_CTRL ^= bUEP_T_TOG;
        } else {
            // A control read always ends with a DATA1 status OUT.
            UEP0_T_LEN = 0;
            UEP0_CTRL = bUEP_R_TOG | UEP_R_RES_ACK | UEP_T_RES_NAK;
        }
        return;
    }
    if (phase == SET_ADDRESS) USB_DEV_AD = pending_value;
    if (phase == SET_CONFIG) configure(pending_value);
    if (phase == COMMIT_REPORT) {
        copy_report(received, control_data);
        rx_ready = 1;
    }
    control_idle();
}

static void control_out(void) {
    if (phase != WRITE_REPORT) {
        if (phase == READ_DATA && !USB_RX_LEN) control_idle();
        else stall(); // Release any reserved OUT mailbox on malformed status.
        return;
    }
    if (USB_RX_LEN != EP0_SIZE) {
        stall();
        return;
    }
    for (uint8_t i = 0; i < EP0_SIZE; ++i) control_data[offset++] = ep0[i];
    UEP0_CTRL ^= bUEP_R_TOG;
    if (offset == REPORT_SIZE) {
        phase = COMMIT_REPORT;
        UEP0_T_LEN = 0;
        UEP0_CTRL = bUEP_T_TOG | bUEP_R_TOG | UEP_R_RES_ACK | UEP_T_RES_ACK;
    }
}

void usb_poll(void) {
    if (UIF_BUS_RST) {
        USB_DEV_AD = 0;
        control_idle();
        configure(0);
        UIF_TRANSFER = 0;
        UIF_BUS_RST = 0;
    } else if (UIF_TRANSFER) {
        switch (USB_INT_ST & (MASK_UIS_TOKEN | MASK_UIS_ENDP)) {
        case UIS_TOKEN_SETUP: control_setup(); break;
        case UIS_TOKEN_IN: control_in(); break;
        case UIS_TOKEN_OUT: if (U_TOG_OK) control_out(); break;
        case UIS_TOKEN_OUT | 1:
            if (U_TOG_OK) {
                UEP1_CTRL ^= bUEP_R_TOG;
                if (USB_RX_LEN == REPORT_SIZE && !rx_ready && configured) {
                    copy_report(received, ep1);
                    rx_ready = 1;
                }
                update_ep1();
            }
            break;
        case UIS_TOKEN_IN | 1:
            UEP1_CTRL ^= bUEP_T_TOG;
            tx_busy = 0;
            update_ep1();
            break;
        }
        UIF_TRANSFER = 0;
    }
    // Selective suspend preserves the USB configuration and pending reports.
    if (UIF_SUSPEND) UIF_SUSPEND = 0;
}

void usb_init(void) {
    IE_USB = 0;
    USB_CTRL = 0;
    UDEV_CTRL = bUD_PD_DIS;
    USB_DEV_AD = 0;
    UEP0_DMA = 0;
    UEP1_DMA = EP1_BASE;
    UEP4_1_MOD = bUEP1_RX_EN | bUEP1_TX_EN;
    UEP2_3_MOD = 0;
    control_idle();
    configure(0);
    USB_INT_FG = 0x1F;
    USB_INT_EN = bUIE_BUS_RST | bUIE_TRANSFER | bUIE_SUSPEND;
    USB_CTRL = bUC_DEV_PU_EN | bUC_INT_BUSY | bUC_DMA_EN;
    UDEV_CTRL = bUD_PD_DIS | bUD_PORT_EN;
}

uint8_t usb_reset(void) {
    uint8_t changed = reset_pending;
    reset_pending = 0;
    return changed;
}

uint8_t usb_receive(__xdata uint8_t *report) {
    if (reset_pending || !rx_ready) return 0;
    copy_report(report, received);
    rx_ready = 0;
    if (phase == WRITE_REPORT) UEP0_CTRL &= ~MASK_UEP_R_RES;
    update_ep1();
    return 1;
}

uint8_t usb_idle(void) {
    return configured && !reset_pending && !tx_busy;
}

uint8_t usb_send(const __xdata uint8_t *report) {
    if (!usb_idle() || halt_in) return 0;
    copy_report(ep1 + TX_BASE, report);
    UEP1_T_LEN = REPORT_SIZE;
    tx_busy = 1;
    update_ep1();
    return 1;
}
