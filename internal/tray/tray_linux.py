"""A single-click StatusNotifierItem for the user's graphical session."""

import base64
import os
import shutil
import subprocess
import sys
import time

try:
    from gi.repository import Gio, GLib
except ImportError:
    sys.exit("Для значка Openwe нужен Python 3 с PyGObject (gi).")

client, pixmap = sys.argv[1], base64.b64decode(sys.argv[2])
terminals = (
    ("xdg-terminal-exec", []),
    ("konsole", ["-e"]),
    ("gnome-terminal", ["--"]),
    ("xfce4-terminal", ["-x"]),
    ("kgx", ["--"]),
    ("x-terminal-emulator", ["-e"]),
    ("xterm", ["-e"]),
)
launcher = next(([path, *args, client] for name, args in terminals
                 if (path := shutil.which(name))), None)
if launcher is None:
    sys.exit("Не найден графический терминал для запуска Openwe.")

try:
    bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
except GLib.Error:
    sys.exit("Нет графической сессии D-Bus для значка Openwe.")

def activate(_bus, _sender, _path, _interface, _name, _parameters, call):
    try:
        command = launcher
        if not (os.environ.get("DISPLAY") or os.environ.get("WAYLAND_DISPLAY")) and shutil.which("systemd-run"):
            command = ["systemd-run", "--user", "--collect", "--no-block", "--", *launcher]
        subprocess.Popen(command, start_new_session=True)
    except OSError:
        call.return_dbus_error("org.openwe.LaunchFailed", "Не удалось открыть Openwe")
    else:
        call.return_value(None)

properties = {
    "Category": ("s", "ApplicationStatus"),
    "Id": ("s", "openwe"),
    "Title": ("s", "Openwe"),
    "Status": ("s", "Active"),
    "IconName": ("s", ""),
    "IconPixmap": ("a(iiay)", [(16, 16, list(pixmap))]),
    "ItemIsMenu": ("b", False),
}

def get_property(_bus, _sender, _path, _interface, name):
    return GLib.Variant(*properties[name])

watchers = ("org.kde.StatusNotifierWatcher", "org.freedesktop.StatusNotifierWatcher")
# The graphical panel can start after the login unit.
for _ in range(30):
    names = bus.call_sync("org.freedesktop.DBus", "/org/freedesktop/DBus",
                          "org.freedesktop.DBus", "ListNames", None, None,
                          Gio.DBusCallFlags.NONE, 2000, None).unpack()[0]
    if any(name in names for name in watchers):
        break
    time.sleep(1)

for domain in ("org.kde", "org.freedesktop"):
    interface = domain + ".StatusNotifierItem"
    watcher = domain + ".StatusNotifierWatcher"
    members = "".join(
        f'<property name="{name}" type="{kind}" access="read"/>'
        for name, (kind, _) in properties.items()
    )
    xml = (f'<node><interface name="{interface}">{members}'
           '<method name="Activate"><arg type="i"/><arg type="i"/></method>'
           '</interface></node>')
    node = Gio.DBusNodeInfo.new_for_xml(xml)
    registration = bus.register_object("/StatusNotifierItem", node.interfaces[0], activate, get_property)
    try:
        bus.call_sync(watcher, "/StatusNotifierWatcher", watcher,
                      "RegisterStatusNotifierItem",
                      GLib.Variant("(s)", ("/StatusNotifierItem",)),
                      None, Gio.DBusCallFlags.NO_AUTO_START, 2000, None)
    except GLib.Error:
        bus.unregister_object(registration)
        continue
    try:
        GLib.MainLoop().run()
    except KeyboardInterrupt:
        pass
    break
else:
    sys.exit("Графическая среда не предоставила системный трей (StatusNotifierWatcher).")
