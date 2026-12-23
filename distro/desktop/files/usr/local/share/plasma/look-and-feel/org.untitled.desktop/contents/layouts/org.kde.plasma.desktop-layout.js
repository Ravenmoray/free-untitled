// The desktop's first layout, made at a person's first sign-in: a menu
// bar along the top with the app's menus, a dock along the bottom, and
// the wallpaper.  Plasma's scripting API; see
// https://develop.kde.org/docs/plasma/scripting/

// Plasma 6.7 reads a widget's settings when it's added, before this
// script writes them, and shows them only from the next sign-in unless
// told to read them again.
function settingsWritten(widget) {
    if (typeof widget.reloadConfig === "function")
        widget.reloadConfig();
}

// Desktop: the wallpaper, and icons for the Desktop folder down the
// right-hand side.
desktopsForActivity(currentActivity()).forEach(function (desktop) {
    desktop.wallpaperPlugin = "org.kde.image";
    desktop.currentConfigGroup = ["Wallpaper", "org.kde.image", "General"];
    desktop.writeConfig("Image", "file:///usr/local/share/wallpapers/Untitled/");
    desktop.currentConfigGroup = ["General"];
    desktop.writeConfig("arrangement", 1);      // in columns
    desktop.writeConfig("alignment", 1);        // from the right
});

// Menu bar: the system menu, the app's menus, then status and the clock.
var bar = new Panel;
bar.location = "top";
bar.height = 28;
// Flush with the top of the screen.  Plasma 6 panels float by default;
// the property isn't in the documented API, but Plasma uses it.
bar.floating = false;
bar.hiding = "none";

var menu = bar.addWidget("org.kde.plasma.kickoff");
menu.currentConfigGroup = ["General"];
menu.writeConfig("icon", "/usr/local/share/untitled/logo-mark.svg");
settingsWritten(menu);

bar.addWidget("org.kde.plasma.appmenu");
bar.addWidget("org.kde.plasma.panelspacer");
bar.addWidget("org.kde.plasma.systemtray");

var clock = bar.addWidget("org.kde.plasma.digitalclock");
clock.currentConfigGroup = ["Appearance"];
clock.writeConfig("showDate", true);
clock.writeConfig("dateFormat", "custom");
clock.writeConfig("customDateFormat", "ddd d MMM");
clock.writeConfig("dateDisplayFormat", 1);     // beside the time
settingsWritten(clock);

// Dock: apps kept in it and apps running, then the trash.
var dock = new Panel;
dock.location = "bottom";
dock.height = 60;
dock.alignment = "center";
dock.lengthMode = "fit";
dock.hiding = "none";

var apps = dock.addWidget("org.kde.plasma.icontasks");
apps.currentConfigGroup = ["General"];
// KConfig keeps a list as one comma-separated string.
apps.writeConfig("launchers", [
    "applications:org.kde.dolphin.desktop",
    "applications:org.kde.konsole.desktop",
    "applications:org.kde.kate.desktop",
    "applications:org.kde.gwenview.desktop",
    "applications:org.kde.kcalc.desktop",
    "applications:systemsettings.desktop"
].join(","));
apps.writeConfig("showOnlyCurrentDesktop", false);
apps.writeConfig("groupingStrategy", 1);       // one icon per app
settingsWritten(apps);

dock.addWidget("org.kde.plasma.marginsseparator");
dock.addWidget("org.kde.plasma.trash");
