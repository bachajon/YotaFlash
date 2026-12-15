/* Host stand-in for ESP-IDF's esp_heap_caps.h. */
#pragma once
#include <stdlib.h>
#define MALLOC_CAP_SPIRAM 0
#define MALLOC_CAP_8BIT 0
static inline void *heap_caps_malloc(size_t n, int caps) { (void)caps; return malloc(n); }
