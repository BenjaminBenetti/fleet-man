// GNOME 49 removed X11 sessions before Mutter's devkit could resize its
// virtual monitor. Use Mutter's own session APIs on the private bus. Only
// the PipeWire consumer changes size. The monitor, input session and apps
// stay alive across resizes and viewer reconnects.
imports.gi.versions.Gtk = imports.gi.versions.GdkX11 = '3.0';
const {Gtk, Gdk, GdkX11, Gst, GstVideo, Gio, GLib} = imports.gi;
Gtk.init(null);
Gst.init(null);

const bus = Gio.DBus.session;
const remote = 'org.gnome.Mutter.RemoteDesktop';
const cast = 'org.gnome.Mutter.ScreenCast';
const variant = (type, values) => new GLib.Variant(type, values);
function call(service, path, iface, method, args = null) {
    return bus.call_sync(service, path, iface, method, args, null, 0, 5000, null).deepUnpack()[0];
}

const input = call(remote, '/org/gnome/Mutter/RemoteDesktop', remote, 'CreateSession');
const sessionId = call(remote, input, 'org.freedesktop.DBus.Properties', 'Get',
    variant('(ss)', [remote + '.Session', 'SessionId']));
const session = call(cast, '/org/gnome/Mutter/ScreenCast', cast, 'CreateSession',
    variant('(a{sv})', [{'remote-desktop-session-id': sessionId}]));
const stream = call(cast, session, cast + '.Session', 'RecordVirtual',
    variant('(a{sv})', [{'cursor-mode': variant('u', 1), 'is-platform': variant('b', true)}]));

// Start at the real screen size so Mutter can finish bringing up its
// initial monitor before the first resize. Draw the cursor in that stream.
const screen = Gdk.Screen.get_default();
const win = new Gtk.Window({decorated: false, title: 'Fleet GNOME',
    default_width: screen.get_width(), default_height: screen.get_height()});
win.set_app_paintable(true);
win.add_events(Gdk.EventMask.POINTER_MOTION_MASK | Gdk.EventMask.BUTTON_PRESS_MASK |
    Gdk.EventMask.BUTTON_RELEASE_MASK | Gdk.EventMask.SCROLL_MASK);
win.realize();
win.get_window().set_cursor(Gdk.Cursor.new_for_display(win.get_display(), Gdk.CursorType.BLANK_CURSOR));

function notify(event, signature, ...values) {
    bus.call(remote, input, remote + '.Session', 'Notify' + event,
        variant(signature, values), null, 0, 2000, null, null);
}
function motion(event) {
    const [, x, y] = event.get_coords();
    notify('PointerMotionAbsolute', '(sdd)', stream, x, y);
}
win.connect('motion-notify-event', (_, event) => motion(event));
for (const down of [true, false]) {
    const action = down ? 'press' : 'release';
    win.connect('key-' + action + '-event', (_, event) => {
        // X11 keycodes are evdev keycodes plus eight.
        const [, code] = event.get_keycode();
        if (code >= 8)
            notify('KeyboardKeycode', '(ub)', code - 8, down);
        return true;
    });
    win.connect('button-' + action + '-event', (_, event) => {
        // Convert X buttons to Linux BTN_LEFT, BTN_MIDDLE and BTN_RIGHT.
        const [, button] = event.get_button();
        const code = [0, 0x110, 0x112, 0x111][button];
        if (code && (!down || event.get_event_type() === Gdk.EventType.BUTTON_PRESS)) {
            motion(event);
            notify('PointerButton', '(ib)', code, down);
        }
        return true;
    });
}
win.connect('scroll-event', (_, event) => {
    const [, direction] = event.get_scroll_direction();
    if (direction <= Gdk.ScrollDirection.RIGHT)
        notify('PointerAxisDiscrete', '(ui)', direction >> 1, direction % 2 ? 1 : -1);
    return true;
});

let video;
function display(node) {
    video = Gst.parse_launch('pipewiresrc path=' + node + ' ! capsfilter name=monitor ' +
        '! videoconvert ! ximagesink name=sink handle-events=false sync=false');
    const messages = video.get_bus();
    messages.add_signal_watch();
    messages.connect('message::error', (_, msg) => {
        logError(msg.parse_error()[0]);
        Gtk.main_quit();
    });
    let width, height;
    function resize(w, h) {
        if (width === w && height === h)
            return;
        width = w;
        height = h;
        // Re-negotiate even if the guest is idle and has no new frames.
        // ximagesink also needs to read the new X window geometry.
        video.set_state(Gst.State.NULL);
        video.get_by_name('sink').set_window_handle(win.get_window().get_xid());
        video.get_by_name('monitor').caps = Gst.Caps.from_string(
            'video/x-raw,format=BGRx,width=' + w + ',height=' + h);
        video.set_state(Gst.State.PLAYING);
    }
    resize(screen.get_width(), screen.get_height());
    win.connect('size-allocate', (_, area) => resize(area.width, area.height));
    win.show_all();
    const [, x, y] = win.get_display().get_default_seat().get_pointer().get_position();
    notify('PointerMotionAbsolute', '(sdd)', stream, x, y);
}
bus.signal_subscribe(cast, cast + '.Stream', 'PipeWireStreamAdded', stream, null, 0,
    (_bus, _sender, _path, _iface, _signal, value) => {
        try {
            display(value.deepUnpack()[0]);
        } catch (error) {
            logError(error, 'GNOME 49 needs GStreamer pipewiresrc, videoconvert and ximagesink');
            Gtk.main_quit();
        }
    });
bus.signal_subscribe(remote, remote + '.Session', 'Closed', input, null, 0, () => Gtk.main_quit());
call(remote, input, remote + '.Session', 'Start');
Gtk.main();
if (video)
    video.set_state(Gst.State.NULL);
