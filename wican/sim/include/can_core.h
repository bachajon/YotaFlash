/* Host stand-in for can_manager's can_core.h: the frame type only. */
#pragma once
#include <stdbool.h>
#include <stdint.h>
typedef struct
{
    uint32_t id;
    bool     ext;
    bool     rtr;
    uint8_t  dlc;
    uint8_t  data[8];
    uint32_t ts_us;
} can_core_frame_t;
