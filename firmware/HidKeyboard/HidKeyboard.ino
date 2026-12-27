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

void setup() {
  USBInit();
  delay(500);
}

void loop() {
  USB_CheckBootloader();
  delay(1000);
  Keyboard_press(KEY_CAPS_LOCK);
  delay(10);
  Keyboard_release(KEY_CAPS_LOCK);
}
