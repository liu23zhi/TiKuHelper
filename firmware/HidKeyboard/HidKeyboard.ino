/*
  HID Keyboard example


  created 2020
  by Deqing Sun for use with CH55xduino

  This example code is in the public domain.

*/
#ifndef USER_USB_RAM
#error "This example needs to be compiled with a USER USB setting"
#endif

#include "USBHIDKeyboard.h"
#include "USBhandler.h"
#include "FirmwareActions.h"

static uint8_t actionDone = 0;

void setup() {
  USBInit();
  delay(500);
}

void loop() {
  USB_CheckBootloader();
  if (!actionDone && UsbConfig) {
    actionDone = 1;
    FirmwareActions_RunOnce();
  }
  delay(10);
}
