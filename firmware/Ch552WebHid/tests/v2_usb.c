// Host-only state-machine tests. No USB timing, driver, or hardware is simulated.
#include <assert.h>
#include <stdio.h>
#include <string.h>

#define __xdata
#define __code
#define __at(x)
#include "v2/Usb.c"

uint8_t uid[4] = {0x00, 0xA5, 0xE0, 0x8F};
#ifndef BOOT0
uint8_t product[66];
#endif

#define RX (UEP1_CTRL & MASK_UEP_R_RES)
#define TX (UEP1_CTRL & MASK_UEP_T_RES)
#define EP0_RX (UEP0_CTRL & MASK_UEP_R_RES)
#define EP0_TX (UEP0_CTRL & MASK_UEP_T_RES)

static void transfer(uint8_t token, uint8_t length, uint8_t toggle_ok) {
    USB_INT_ST = token;
    USB_RX_LEN = length;
    U_TOG_OK = toggle_ok;
    UIF_TRANSFER = 1;
    usb_poll();
    assert(!UIF_TRANSFER);
}

static void setup(uint8_t type, uint8_t req, uint16_t value, uint16_t index, uint16_t length) {
    uint8_t bytes[] = {type, req, (uint8_t)value, value >> 8, (uint8_t)index,
                       index >> 8, (uint8_t)length, length >> 8};
    for (unsigned i = 0; i < 8; i++) ep0[i] = bytes[i];
    transfer(UIS_TOKEN_SETUP, 8, 1);
}

static void status_in(void) {
    assert(EP0_TX == UEP_T_RES_ACK && !UEP0_T_LEN && (UEP0_CTRL & bUEP_T_TOG));
    transfer(UIS_TOKEN_IN, 0, 1);
    assert(EP0_TX == UEP_T_RES_NAK);
}

static void check_read(const uint8_t *expected, unsigned size, unsigned requested) {
    unsigned got = 0, packets = 0;
    while (EP0_TX == UEP_T_RES_ACK) {
        assert(UEP0_T_LEN <= 8 && packets < 64);
        assert(!!(UEP0_CTRL & bUEP_T_TOG) == !(packets % 2));
        assert(got + UEP0_T_LEN <= size && got + UEP0_T_LEN <= requested);
        for (unsigned i = 0; i < UEP0_T_LEN; i++) assert(ep0[i] == expected[got++]);
        packets++;
        transfer(UIS_TOKEN_IN, 0, 1);
    }
    assert(got == (size < requested ? size : requested));
    assert(packets == (got + 7) / 8 + (got < requested && got % 8 == 0));
    assert(EP0_TX == UEP_T_RES_NAK && EP0_RX == UEP_R_RES_ACK && (UEP0_CTRL & bUEP_R_TOG));
    transfer(UIS_TOKEN_OUT, 0, 1);
}

static void reset_bus(void) {
    UIF_BUS_RST = UIF_TRANSFER = 1; // Reset takes priority over the stale token.
    usb_poll();
    assert(!USB_DEV_AD && !UIF_TRANSFER && !UIF_BUS_RST && !configured);
    assert(RX == UEP_R_RES_NAK && TX == UEP_T_RES_NAK);
}

static void set_config(uint8_t value) {
    setup(0, USB_SET_CONFIGURATION, value, 0, 0);
    status_in();
    assert(configured == value);
}

static void enumerate(void) {
    IE_USB = 1;
    usb_init();
    assert(!IE_USB && !EA && UEP0_DMA == 0 && UEP1_DMA == 16);
    assert(!usb_idle());
    reset_bus();
    assert(sizeof(device_desc) == 18 && device_desc[7] == 8);
    assert(!memcmp(device_desc + 8, (uint8_t[]){9, 0x12, 0x5D, 0xC5}, 4));
    assert(sizeof(config_desc) == 41 && config_desc[2] == 41);
    assert(config_desc[14] == 3 && !config_desc[15] && !config_desc[16]);
    assert(config_desc[29] == 0x81 && config_desc[36] == 1);
    assert(config_desc[31] == 32 && config_desc[38] == 32);
    assert(config_desc[25] == sizeof(report_desc) && !memchr(report_desc, 0x85, sizeof(report_desc)));
    assert(!memcmp(report_desc, (uint8_t[]){6, 0x52, 0xFF, 9, 2}, 5));
    assert(device_desc[15] == 1 && device_desc[16] == 2);
    setup(0x80, USB_GET_DESCRIPTOR, 0x100, 0, 8);
    check_read(device_desc, 18, 8);
    setup(0, USB_SET_ADDRESS, 51, 0, 0);
    assert(!USB_DEV_AD);
    status_in();
    assert(USB_DEV_AD == 51);
    setup(0x80, USB_GET_DESCRIPTOR, 0x200, 0, 65535);
    check_read(config_desc, 41, 65535);
    setup(0x80, USB_GET_DESCRIPTOR, 0x300, 0, 255);
    check_read(lang_desc, sizeof(lang_desc), 255);
#ifdef BOOT0
    setup(0x80, USB_GET_DESCRIPTOR, 0x301, 0x409, 255);
    check_read(product_desc, sizeof(product_desc), 255);
    assert(product_desc[0] == sizeof(product_desc));
    for (unsigned i = 0; i < 14; i++)
        assert(product_desc[2 + i * 2] == "CH552 Recovery"[i] && product_desc[3 + i * 2] == 0);
#else
    // Product names may contain non-ASCII UTF-16, including a surrogate pair.
    product[0] = sizeof(product);
    product[1] = 3;
    for (unsigned i = 2; i < sizeof(product); i += 2) {
        product[i] = 0x2d;
        product[i + 1] = 0x4e;
    }
    memcpy(product + 62, (uint8_t[]){0x3d, 0xd8, 0x00, 0xde}, 4);
    setup(0x80, USB_GET_DESCRIPTOR, 0x301, 0x409, 255);
    check_read(product, sizeof(product), 255);
    setup(0x80, USB_GET_DESCRIPTOR, 0x301, 0x409, 64);
    check_read(product, sizeof(product), 64);
    product[0] = 64;
    setup(0x80, USB_GET_DESCRIPTOR, 0x301, 0x409, 255);
    check_read(product, 64, 255);
    for (unsigned i = 0; i < 4; i++) {
        product[0] = ((uint8_t[]){2, 65, 68, 255})[i];
        setup(0x80, USB_GET_DESCRIPTOR, 0x301, 0x409, 255);
        assert(EP0_TX == UEP_T_RES_STALL);
    }
#endif
    setup(0x80, USB_GET_DESCRIPTOR, 0x302, 0x409, 255);
    check_read((uint8_t[]){18, 3, '0', 0, '0', 0, 'A', 0, '5', 0,
                         'E', 0, '0', 0, '8', 0, 'F', 0}, 18, 255);
    setup(0x80, USB_GET_DESCRIPTOR, 0x3EE, 0, 255);
    assert(EP0_TX == UEP_T_RES_STALL && EP0_RX == UEP_R_RES_STALL);
    set_config(1);
    setup(0x81, USB_GET_DESCRIPTOR, 0x2200, 0, 255);
    check_read(report_desc, sizeof(report_desc), 255);
    setup(0x21, HID_SET_IDLE, 0, 0, 0);
    status_in();
    setup(0xA1, HID_GET_REPORT, 0x100, 0, 64);
    check_read((uint8_t[32]){0}, 32, 64); // Exact multiple of eight plus a ZLP.
}

int main(void) {
    uint8_t msg[32], result[32];
    for (unsigned i = 0; i < sizeof(msg); i++) msg[i] = i + 1;
    enumerate();
    for (unsigned i = 0; i < 32; i++) ep1[i] = msg[i];
    transfer(UIS_TOKEN_OUT | 1, 32, 1);
    assert(RX == UEP_R_RES_NAK && !usb_receive(result));
    assert(usb_reset() && !usb_reset() && usb_idle()); // Keep the first post-reset packet.
    assert(usb_receive(result) && !memcmp(result, msg, 32) && RX == UEP_R_RES_ACK);
    uint8_t previous = UEP1_CTRL;
    transfer(UIS_TOKEN_OUT | 1, 32, 0);
    assert(!usb_receive(result) && previous == UEP1_CTRL);
    transfer(UIS_TOKEN_OUT | 1, 31, 1);
    assert(!usb_receive(result) && (UEP1_CTRL ^ previous) == bUEP_R_TOG);
    assert(usb_send(msg) && !usb_idle() && !usb_send(result) && TX == UEP_T_RES_ACK && UEP1_T_LEN == 32);
    for (unsigned i = 0; i < 32; i++) assert(ep1[64 + i] == msg[i]);
    transfer(UIS_TOKEN_IN | 1, 0, 1);
    assert(TX == UEP_T_RES_NAK && (UEP1_CTRL & bUEP_T_TOG) && usb_idle());
    setup(0xA1, HID_GET_REPORT, 0x100, 0, 32);
    check_read(msg, 32, 32);
    setup(0xA1, HID_GET_REPORT, 0x200, 0, 32);
    check_read(msg, 32, 32);
    setup(0x21, HID_SET_REPORT, 0x200, 0, 288);
    assert(EP0_TX == UEP_T_RES_STALL);
    setup(0x21, HID_SET_REPORT, 0x201, 0, 32);
    assert(EP0_TX == UEP_T_RES_STALL);

    // Interrupt and control writes share one mailbox. An incomplete control
    // write or a retransmitted DATA packet must never reach the application.
    transfer(UIS_TOKEN_OUT | 1, 32, 1);
    setup(0x21, HID_SET_REPORT, 0x200, 0, 32);
    assert(EP0_RX == UEP_R_RES_NAK && usb_receive(result) && EP0_RX == UEP_R_RES_ACK);
    transfer(UIS_TOKEN_OUT, 7, 1);
    assert(EP0_TX == UEP_T_RES_STALL && RX == UEP_R_RES_ACK && !usb_receive(result));
    setup(0x21, HID_SET_REPORT, 0x200, 0, 32);
    transfer(UIS_TOKEN_OUT, 8, 1);
    setup(0x21, HID_SET_REPORT, 0x200, 0, 32); // Abort/restart.
    for (unsigned j = 0; j < 4; j++) {
        assert(RX == UEP_R_RES_NAK && !!(UEP0_CTRL & bUEP_R_TOG) == !(j % 2));
        for (unsigned i = 0; i < 8; i++) ep0[i] = msg[j * 8 + i];
        transfer(UIS_TOKEN_OUT, 8, 1);
        transfer(UIS_TOKEN_OUT, 8, 0);
        assert(!usb_receive(result));
    }
    status_in();
    assert(usb_receive(result) && !memcmp(result, msg, 32));
    setup(0x21, HID_SET_REPORT, 0x200, 0, 32);
    for (unsigned i = 0; i < 4; i++) transfer(UIS_TOKEN_OUT, 8, 1);
    transfer(UIS_TOKEN_OUT, 0, 1); // Invalid status direction, discard staged data.
    assert(EP0_TX == UEP_T_RES_STALL && RX == UEP_R_RES_ACK && !usb_receive(result));
    assert(usb_send(msg));
    for (unsigned dir = 0; dir < 2; dir++) {
        uint8_t addr = dir ? 0x81 : 1;
        setup(2, USB_SET_FEATURE, 0, addr, 0);
        status_in();
        assert(dir ? TX == UEP_T_RES_STALL : RX == UEP_R_RES_STALL);
        setup(0x82, USB_GET_STATUS, 0, addr, 2);
        check_read((uint8_t[]){1, 0}, 2, 2);
        setup(2, USB_CLEAR_FEATURE, 0, addr, 0);
        status_in();
        assert(!(UEP1_CTRL & (dir ? bUEP_T_TOG : bUEP_R_TOG)));
        assert(RX == UEP_R_RES_ACK && TX == UEP_T_RES_ACK);
    }
    UIF_SUSPEND = 1;
    usb_poll();
    assert(!UIF_SUSPEND && configured && !usb_reset());
    transfer(UIS_TOKEN_OUT | 1, 32, 1);
    reset_bus();
    set_config(1);
    assert(!usb_idle() && usb_reset() && !usb_receive(result) && TX == UEP_T_RES_NAK);
    set_config(0);
    assert(usb_reset() && !usb_send(msg));
    puts("CH552 v2 polled HID transfer and descriptor tests passed");
    return 0;
}
