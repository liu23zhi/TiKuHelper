// Host-only state-machine tests. No USB timing, driver, or hardware is simulated.
#include <assert.h>
#include <stdio.h>
#include <string.h>

#define __xdata
#define __code
#define __at(x)
#define __critical
#define USER_USB_RAM 148
#include "UsbHid.c"

#define RX (UEP1_CTRL & MASK_UEP_R_RES)
#define TX (UEP1_CTRL & MASK_UEP_T_RES)
#define EP0_RX (UEP0_CTRL & MASK_UEP_R_RES)
#define EP0_TX (UEP0_CTRL & MASK_UEP_T_RES)

static void transfer(uint8_t token, uint8_t length, uint8_t toggle_ok) {
    USB_INT_ST = token;
    USB_RX_LEN = length;
    U_TOG_OK = toggle_ok;
    UIF_TRANSFER = 1;
    USBInterrupt();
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
    USBInterrupt();
    assert(!USB_DEV_AD && !UIF_TRANSFER && !UIF_BUS_RST && !hid_configured());
    assert(RX == UEP_R_RES_NAK && TX == UEP_T_RES_NAK);
}

static void set_config(uint8_t value) {
    setup(0, USB_SET_CONFIGURATION, value, 0, 0);
    status_in();
    assert(hid_configured() == value);
}

static void enumerate(void) {
    hid_init();
    assert(IE_USB && EA && UEP0_DMA == 0 && UEP1_DMA == 16);
    reset_bus();
    assert(sizeof(device_desc) == 18 && device_desc[7] == 8);
    assert(!memcmp(device_desc + 8, (uint8_t[]){9, 0x12, 0x5D, 0xC5}, 4));
    assert(sizeof(config_desc) == 41 && config_desc[2] == 41);
    assert(config_desc[14] == 3 && !config_desc[15] && !config_desc[16]);
    assert(config_desc[29] == 0x81 && config_desc[36] == 1);
    assert(config_desc[31] == 32 && config_desc[38] == 32);
    assert(config_desc[25] == sizeof(report_desc) && !memchr(report_desc, 0x85, sizeof(report_desc)));
    assert(!memcmp(report_desc, (uint8_t[]){6, 0x52, 0xFF, 9, 1}, 5));
    setup(0x80, USB_GET_DESCRIPTOR, 0x100, 0, 8);
    check_read(device_desc, 18, 8);
    setup(0, USB_SET_ADDRESS, 51, 0, 0);
    assert(!USB_DEV_AD);
    status_in();
    assert(USB_DEV_AD == 51);
    setup(0x80, USB_GET_DESCRIPTOR, 0x200, 0, 65535);
    check_read(config_desc, 41, 65535);
    setup(0x80, USB_GET_DESCRIPTOR, 0x301, 0x409, 255);
    check_read(product_desc, sizeof(product_desc), 255);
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
    assert(RX == UEP_R_RES_NAK && !hid_receive(result));
    assert(hid_take_reset() && !hid_take_reset()); // Keep the first post-reset packet.
    assert(hid_receive(result) && !memcmp(result, msg, 32) && RX == UEP_R_RES_ACK);
    uint8_t previous = UEP1_CTRL;
    transfer(UIS_TOKEN_OUT | 1, 32, 0);
    assert(!hid_receive(result) && previous == UEP1_CTRL);
    transfer(UIS_TOKEN_OUT | 1, 31, 1);
    assert(!hid_receive(result) && (UEP1_CTRL ^ previous) == bUEP_R_TOG);
    assert(hid_send(msg) && !hid_send(result) && TX == UEP_T_RES_ACK && UEP1_T_LEN == 32);
    for (unsigned i = 0; i < 32; i++) assert(ep1[64 + i] == msg[i]);
    transfer(UIS_TOKEN_IN | 1, 0, 1);
    assert(TX == UEP_T_RES_NAK && (UEP1_CTRL & bUEP_T_TOG));

    // Interrupt and control writes share one mailbox. An incomplete control
    // write or a retransmitted DATA packet must never reach the application.
    transfer(UIS_TOKEN_OUT | 1, 32, 1);
    setup(0x21, HID_SET_REPORT, 0x200, 0, 32);
    assert(EP0_RX == UEP_R_RES_NAK && hid_receive(result) && EP0_RX == UEP_R_RES_ACK);
    transfer(UIS_TOKEN_OUT, 7, 1);
    assert(EP0_TX == UEP_T_RES_STALL && RX == UEP_R_RES_ACK && !hid_receive(result));
    setup(0x21, HID_SET_REPORT, 0x200, 0, 32);
    transfer(UIS_TOKEN_OUT, 8, 1);
    setup(0x21, HID_SET_REPORT, 0x200, 0, 32); // Abort/restart.
    for (unsigned j = 0; j < 4; j++) {
        assert(RX == UEP_R_RES_NAK && !!(UEP0_CTRL & bUEP_R_TOG) == !(j % 2));
        for (unsigned i = 0; i < 8; i++) ep0[i] = msg[j * 8 + i];
        transfer(UIS_TOKEN_OUT, 8, 1);
        transfer(UIS_TOKEN_OUT, 8, 0);
        assert(!hid_receive(result));
    }
    status_in();
    assert(hid_receive(result) && !memcmp(result, msg, 32));
    setup(0x21, HID_SET_REPORT, 0x200, 0, 32);
    for (unsigned i = 0; i < 4; i++) transfer(UIS_TOKEN_OUT, 8, 1);
    transfer(UIS_TOKEN_OUT, 0, 1); // Invalid status direction, discard staged data.
    assert(EP0_TX == UEP_T_RES_STALL && RX == UEP_R_RES_ACK && !hid_receive(result));
    assert(hid_send(msg));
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
    USBInterrupt();
    assert(!UIF_SUSPEND && hid_configured() && !hid_take_reset());
    transfer(UIS_TOKEN_OUT | 1, 32, 1);
    reset_bus();
    set_config(1);
    assert(hid_take_reset() && !hid_receive(result) && TX == UEP_T_RES_NAK);
    set_config(0);
    assert(hid_take_reset() && !hid_send(msg));
    puts("CH552 USB control and interrupt transfer tests passed");
    return 0;
}
