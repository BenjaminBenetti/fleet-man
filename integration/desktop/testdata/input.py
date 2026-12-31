"""A fullscreen SDL2 client for the optional desktop input integration test."""

import ctypes as c
import json
import select
import struct
import sys

sdl = c.CDLL("libSDL2-2.0.so.0")
ptr, integer, uint = c.c_void_p, c.c_int, c.c_uint32


def bind(name, result, *args):
    function = getattr(sdl, "SDL_" + name)
    function.restype = result
    function.argtypes = args
    return function


error = bind("GetError", c.c_char_p)
create = bind("CreateWindow", ptr, c.c_char_p, integer, integer, integer, integer, uint)
size = bind("GetWindowSize", None, ptr, c.POINTER(integer), c.POINTER(integer))
flags = bind("GetWindowFlags", uint, ptr)
surface = bind("GetWindowSurface", ptr, ptr)
update = bind("UpdateWindowSurface", integer, ptr)
grab = bind("SetWindowGrab", None, ptr, integer)
grabbed = bind("GetWindowGrab", integer, ptr)
relative = bind("SetRelativeMouseMode", integer, integer)
captured = bind("GetRelativeMouseMode", integer)
poll = bind("PollEvent", integer, ptr)

if bind("Init", integer, uint)(0x20) != 0:  # SDL_INIT_VIDEO
    raise RuntimeError(error())
window = create(b"Fleet input test", 0, 0, 640, 480, 0x1005)  # FULLSCREEN_DESKTOP | SHOWN
if not window:
    raise RuntimeError(error())


def draw():
    # A Wayland window needs a committed buffer to receive focus.
    if not surface(window) or update(window) != 0:
        raise RuntimeError(error())


draw()
event = c.create_string_buffer(128)
width, height = integer(), integer()
state = {}
while True:
    while poll(event):
        # SDL2's public SDL_Event union, using the fixed-width fields in
        # SDL_WindowEvent, SDL_MouseMotionEvent and SDL_MouseButtonEvent.
        raw = event.raw
        kind = struct.unpack_from("=I", raw)[0]
        if kind == 0x200 and raw[12] == 6:  # SIZE_CHANGED
            draw()
        elif kind == 0x400:
            buttons, x, y, dx, dy = struct.unpack_from("=Iiiii", raw, 16)
            state.update(x=x, y=y, dx=state.get("dx", 0) + dx, dy=state.get("dy", 0) + dy)
            if buttons & 1 and (dx or dy):
                state["drag"] = True
        elif kind in (0x401, 0x402):
            name = "down" if raw[17] else "up"
            state[name] = state.get(name, 0) | (1 << (raw[16] - 1))
        elif kind == 0x403:
            state["wheel"] = state.get("wheel", 0) + struct.unpack_from("=i", raw, 20)[0]
        elif kind == 0x300 and struct.unpack_from("=i", raw, 20)[0] == ord("b"):
            state["key"] = True

    if not select.select([sys.stdin], [], [], 0.005)[0]:
        continue
    line = sys.stdin.readline()
    if not line:
        break
    command = line.strip()
    if command in ("grab", "release"):
        enable = command == "grab"
        grab(window, enable)
        if relative(enable) != 0:
            raise RuntimeError(error())
    if command:
        state.clear()
    size(window, c.byref(width), c.byref(height))
    print(json.dumps(dict(state, width=width.value, height=height.value,
                          fullscreen=bool(flags(window) & 1),
                          focused=bool(flags(window) & 0x200),
                          grabbed=bool(grabbed(window)), captured=bool(captured()))))

bind("Quit", None)()
