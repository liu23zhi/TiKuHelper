#include "UsbHid.h"
#include "include/ch5xx.h"
#include "include/ch5xx_usb.h"

#define EP0_SIZE 8
#define REPORT_SIZE 32
#define EP1_BASE 16
#define TX_BASE 64

#if USER_USB_RAM < (EP1_BASE + 128)
#error "Select CH552 USER CODE with 148 bytes of USB RAM"
#endif

// Full speed, one non-boot HID interface, no report IDs or feature reports.
static const __code uint8_t device_desc[] = {
    18, 1, 0x10, 0x01, 0, 0, 0, EP0_SIZE,
    0x09, 0x12, 0x5D, 0xC5, 0x00, 0x02, 0, 1, 0, 1
};
static const __code uint8_t report_desc[] = {
    0x06, 0x52, 0xFF, 0x09, 1, 0xA1, 1, // Vendor 0xFF52, application 1
    0x15, 0, 0x26, 0xFF, 0, 0x75, 8, 0x95, REPORT_SIZE,
    0x09, 2, 0x81, 2, 0x09, 3, 0x91, 2, 0xC0
};
static const __code uint8_t config_desc[] = {
    9, 2, 41, 0, 1, 1, 0, 0x80, 50,
    9, 4, 0, 0, 2, 3, 0, 0, 0,
    9, 0x21, 0x11, 0x01, 0, 1, 0x22, sizeof(report_desc), 0,
    7, 5, 0x81, 3, REPORT_SIZE, 0, 1,
    7, 5, 0x01, 3, REPORT_SIZE, 0, 1
};
static const __code uint8_t lang_desc[] = {4, 3, 9, 4};
static const __code uint8_t product_desc[] = {
    26, 3, 'C', 0, 'H', 0, '5', 0, '5', 0, '2', 0, ' ', 0,
    'W', 0, 'e', 0, 'b', 0, 'H', 0, 'I', 0, 'D', 0
};

// CH552 DMA needs room for two trailing bytes on short receives. With both
// EP1 directions enabled, TX always starts 64 bytes after RX.
static __xdata __at(0) volatile uint8_t ep0[EP0_SIZE + 2];
static __xdata __at(EP1_BASE) volatile uint8_t ep1[128];
static __xdata volatile uint8_t received[REPORT_SIZE];
static __xdata uint8_t control_data[REPORT_SIZE];
static volatile uint8_t configured, reset_pending, rx_ready, tx_busy;
static volatile uint8_t halt_in, halt_out;

enum { IDLE, READ_DATA, SET_ADDRESS, SET_CONFIG, WRITE_REPORT, COMMIT_REPORT };
static volatile uint8_t phase;
static uint8_t pending_value, offset, remaining, need_zlp;
static const __code uint8_t *descriptor;

// CH55xDuino's vector wrapper calls USBInterrupt. Don't overlay its helpers'
// scratch space with anything interrupted in loop().
#ifdef __SDCC
#pragma save
#pragma nooverlay
#endif

// Toggle bits are software-owned, so a hardware toggle cannot be lost to a
// concurrent register update by the main loop. Only completed packets toggle.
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

// The SETUP packet is still in the DMA buffer until the first IN is staged.
#define SETUP ((const volatile __xdata USB_SETUP_REQ *)ep0)
static uint8_t select_descriptor(void) {
    uint8_t index = SETUP->wValueL;
    if (SETUP->bRequestType == 0x80) {
        if (SETUP->wValueH == 3) {
            if (index > 1) return 0;
            descriptor = index ? product_desc : lang_desc;
            return descriptor[0];
        }
        if (index || SETUP->wIndexL || SETUP->wIndexH) return 0;
        if (SETUP->wValueH == 1) {
            descriptor = device_desc;
            return sizeof(device_desc);
        }
        if (SETUP->wValueH == 2) {
            descriptor = config_desc;
            return sizeof(config_desc);
        }
    } else if (SETUP->bRequestType == 0x81 && !index && !SETUP->wIndexL && !SETUP->wIndexH) {
        if (SETUP->wValueH == 0x21) {
            descriptor = config_desc + 18;
            return 9;
        }
        if (SETUP->wValueH == 0x22) {
            descriptor = report_desc;
            return sizeof(report_desc);
        }
    }
    return 0;
}

static void control_setup(void) {
    uint8_t type = SETUP->bRequestType, req = SETUP->bRequest;
    uint8_t low = SETUP->wValueL, high = SETUP->wValueH, index = SETUP->wIndexL;
    uint16_t length = ((uint16_t)SETUP->wLengthH << 8) | SETUP->wLengthL;
    uint8_t size = 0;
    // A new SETUP always aborts the previous control transfer.
    phase = IDLE;
    update_ep1();
    descriptor = 0;
    offset = 0;
    if (USB_RX_LEN != 8) {
        stall();
        return;
    }
    if (req == USB_GET_DESCRIPTOR && (type == 0x80 || type == 0x81)) {
        size = select_descriptor();
    } else if (SETUP->wIndexH) {
        stall();
        return;
    } else if (type == 0x80 && req == USB_GET_CONFIGURATION && !high && !low && !index) {
        control_data[0] = configured;
        size = 1;
    } else if (type == 0x81 && req == USB_GET_INTERFACE && configured && !high && !low && !index) {
        control_data[0] = 0;
        size = 1;
    } else if (req == USB_GET_STATUS && !high && !low &&
               ((type == 0x80 && !index) || (type == 0x81 && !index && configured) ||
                (type == 0x82 && (index == 0 || index == 0x80 ||
                                  (configured && (index == 1 || index == 0x81)))))) {
        control_data[0] = index == 0x81 ? halt_in : index == 1 ? halt_out : 0;
        control_data[1] = 0;
        size = 2;
    } else if (type == 0 && !length && !index && !high && req == USB_SET_ADDRESS && low < 128) {
        phase = SET_ADDRESS;
        pending_value = low;
    } else if (!length && !index && !high &&
               ((type == 0 && req == USB_SET_CONFIGURATION && low <= 1) ||
                (type == 1 && req == USB_SET_INTERFACE && configured && !low))) {
        phase = SET_CONFIG;
        pending_value = type ? 1 : low;
    } else if (type == 2 && configured && !length && !high && !low &&
               (req == USB_SET_FEATURE || req == USB_CLEAR_FEATURE) &&
               (index == 1 || index == 0x81)) {
        if (index == 1) {
            halt_out = req == USB_SET_FEATURE;
            if (!halt_out) UEP1_CTRL &= ~bUEP_R_TOG;
        } else {
            halt_in = req == USB_SET_FEATURE;
            if (!halt_in) UEP1_CTRL &= ~bUEP_T_TOG;
        }
        update_ep1();
    } else if (type == 0xA1 && configured && !index && !low && req == HID_GET_REPORT &&
               (high == 1 || high == 2)) {
        // Snapshot the last input or output so all four packets agree.
        for (uint8_t i = 0; i < REPORT_SIZE; ++i)
            control_data[i] = high == 1 ? ep1[TX_BASE + i] : received[i];
        size = REPORT_SIZE;
    } else if (type == 0x21 && configured && !index && !low && req == HID_SET_REPORT &&
               high == 2 && length == REPORT_SIZE) {
        phase = WRITE_REPORT;
        update_ep1();
        // The interrupt OUT pipe and control SET_REPORT share one mailbox.
        UEP0_CTRL = bUEP_R_TOG | bUEP_T_TOG | UEP_T_RES_NAK |
                    (rx_ready ? UEP_R_RES_NAK : UEP_R_RES_ACK);
        return;
    } else if (type == 0xA1 && configured && !index && !low && !high && req == HID_GET_IDLE) {
        control_data[0] = 0;
        size = 1;
    } else if (!(type == 0x21 && configured && !index && !low && !high &&
                 req == HID_SET_IDLE && !length)) {
        stall();
        return;
    }
    if (type & 0x80) {
        if (!size || !length) {
            stall();
            return;
        }
        phase = READ_DATA;
        remaining = length < size ? (uint8_t)length : size;
        need_zlp = length > size && !(size % EP0_SIZE);
        next_packet();
    } else {
        UEP0_T_LEN = 0;
    }
    UEP0_CTRL = bUEP_R_TOG | bUEP_T_TOG | UEP_R_RES_ACK | UEP_T_RES_ACK;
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
        for (uint8_t i = 0; i < REPORT_SIZE; ++i) received[i] = control_data[i];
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

void USBInterrupt(void) {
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
                    for (uint8_t i = 0; i < REPORT_SIZE; ++i) received[i] = ep1[i];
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
#ifdef __SDCC
#pragma restore
#endif

void hid_init(void) {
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
    IE_USB = 1;
    EA = 1;
}

uint8_t hid_configured(void) {
    return configured;
}

uint8_t hid_take_reset(void) {
    uint8_t changed;
    __critical {
        changed = reset_pending;
        reset_pending = 0;
    }
    return changed;
}

uint8_t hid_receive(__xdata uint8_t *report) {
    uint8_t ok = 0;
    __critical {
        if (!reset_pending && rx_ready) {
            for (uint8_t i = 0; i < REPORT_SIZE; ++i) report[i] = received[i];
            rx_ready = 0;
            if (phase == WRITE_REPORT) UEP0_CTRL &= ~MASK_UEP_R_RES;
            update_ep1();
            ok = 1;
        }
    }
    return ok;
}

uint8_t hid_send(const __xdata uint8_t *report) {
    uint8_t ok = 0;
    __critical {
        if (!reset_pending && configured && !tx_busy && !halt_in) {
            for (uint8_t i = 0; i < REPORT_SIZE; ++i) ep1[TX_BASE + i] = report[i];
            UEP1_T_LEN = REPORT_SIZE;
            tx_busy = 1;
            update_ep1();
            ok = 1;
        }
    }
    return ok;
}
