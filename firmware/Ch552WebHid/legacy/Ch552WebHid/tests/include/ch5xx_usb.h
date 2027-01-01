typedef struct {
    uint8_t bRequestType, bRequest, wValueL, wValueH;
    uint8_t wIndexL, wIndexH, wLengthL, wLengthH;
} USB_SETUP_REQ;
enum {
    USB_GET_STATUS = 0, USB_CLEAR_FEATURE = 1, USB_SET_FEATURE = 3,
    USB_SET_ADDRESS = 5, USB_GET_DESCRIPTOR = 6, USB_GET_CONFIGURATION = 8,
    USB_SET_CONFIGURATION = 9, USB_GET_INTERFACE = 10, USB_SET_INTERFACE = 11,
    HID_GET_REPORT = 1, HID_GET_IDLE = 2, HID_SET_REPORT = 9, HID_SET_IDLE = 10
};
