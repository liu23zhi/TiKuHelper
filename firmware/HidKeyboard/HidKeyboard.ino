/*
  HID Keyboard firmware for CH552 auxiliary device

  based on CH55xduino HID Keyboard example (Deqing Sun, 2020)

*/
#ifndef USER_USB_RAM
#error "This example needs to be compiled with a USER USB setting"
#endif

#include "USBHIDKeyboard.h"
#include "USBhandler.h"
#include "FirmwareActions.h"
#include "FirmwareUpdateHid.h"

static uint8_t actionDone = 0;

void setup() {
  USBInit();
  FirmwareUpdateHid_Reset();
}

void loop() {
  FirmwareUpdateHid_Tick((uint16_t)millis());
  if (!actionDone && UsbConfig) {
    actionDone = 1;
    FirmwareActions_RunOnce();
  }
  delay(10);
}
