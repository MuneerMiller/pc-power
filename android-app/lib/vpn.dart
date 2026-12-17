// Home VPN: a WireGuard tunnel to the user's own router, so PC Power works away from home.
//
// How it works:
// - The user adds the router's WireGuard profile for this phone in the PC Power window on their PC.
// - When this phone is at home and talks to that PC, it fetches the profile once, over the pinned,
//   encrypted connection, and keeps it in Android's secure storage (Keystore).
// - From then on, whenever the app opens and the PC cannot be reached directly, the app connects the
//   tunnel by itself. It disconnects as soon as the app is closed or left.
// - Only the home network goes through the tunnel; the rest of the phone's internet does not.
import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'main.dart';

class HomeVpn {
  static const _ch = MethodChannel('pcpower/vpn');
  static const _secure = FlutterSecureStorage();
  static const _key = 'home_vpn_conf';

  /// True while this app has the tunnel up.
  static bool up = false;

  /// What the app last tried, for the status line: '', 'connecting', 'up', 'denied', or an error.
  static final status = ValueNotifier<String>('');

  /// True while Android's one-time VPN permission prompt is on screen.
  static bool prompting = false;

  /// Whether the app should connect by itself when away (on unless the user turns it off).
  static bool auto = true;

  /// Name of the stored profile, or '' when there is none.
  static String profileName = '';

  static Future<void> load() async {
    final p = await SharedPreferences.getInstance();
    auto = p.getBool('home_vpn_auto') ?? true;
    profileName = p.getString('home_vpn_name') ?? '';
    try {
      up = await _ch.invokeMethod<String>('state') == 'up';
    } catch (_) {}
    if (up) status.value = 'up';
  }

  static Future<String?> _conf() async {
    try {
      return await _secure.read(key: _key);
    } catch (_) {
      return null;
    }
  }

  static Future<bool> get hasProfile async => profileName.isNotEmpty && (await _conf()) != null;

  static Future<void> setAuto(bool v) async {
    auto = v;
    await (await SharedPreferences.getInstance()).setBool('home_vpn_auto', v);
    if (!v) await disconnect();
  }

  /// Asks a PC at home for this phone's profile, once. Called after the PC answered directly (not
  /// over the tunnel), so the phone is on the home network. The PC refuses anywhere else.
  static Future<void> fetchFrom(Pc pc) async {
    if (up || await hasProfile) return;
    try {
      final r = await Api.vpnProfile(pc);
      final p = r['profile'];
      if (p is! Map || '${p['conf']}'.isEmpty) return;
      await _secure.write(key: _key, value: '${p['conf']}');
      profileName = '${p['name']}';
      await (await SharedPreferences.getInstance()).setString('home_vpn_name', profileName);
      status.value = 'ready';
    } catch (_) {
      // Older PC Power, no profile, or not at home: try again next time.
    }
  }

  /// Connects if the app has a profile, is allowed to, and [atHome] says the PCs cannot be reached
  /// directly. Returns true when the tunnel is up.
  static Future<bool> ensure(Future<bool> Function() atHome) async {
    if (!auto || up) return up;
    final conf = await _conf();
    if (conf == null) return false;
    if (await atHome()) return false;
    status.value = 'connecting';
    try {
      // The first time only, Android asks the user to allow PC Power to make VPN connections.
      prompting = true;
      final allowed = await _ch.invokeMethod<bool>('prepare').whenComplete(() => prompting = false) ?? false;
      if (!allowed) {
        status.value = 'denied';
        return false;
      }
      await _ch.invokeMethod('up', {'conf': conf});
      up = true;
      status.value = 'up';
      await Future.delayed(const Duration(milliseconds: 700)); // let the first handshake finish
      return true;
    } on PlatformException catch (e) {
      status.value = e.message ?? 'Could not connect';
      return false;
    }
  }

  static Future<void> disconnect() async {
    if (!up) return;
    try {
      await _ch.invokeMethod('down');
    } catch (_) {}
    up = false;
    status.value = '';
  }

  /// Removes the profile from this phone (for example after it was replaced on the router).
  static Future<void> forget() async {
    await disconnect();
    await _secure.delete(key: _key);
    profileName = '';
    final p = await SharedPreferences.getInstance();
    await p.remove('home_vpn_name');
    status.value = '';
  }

  /// A short status line for the screen.
  static String describe(String s) => switch (s) {
    'up' => 'Home VPN connected',
    'connecting' => 'Connecting to your home VPN…',
    'denied' => 'Android did not allow the VPN connection. Tap to try again.',
    'ready' => 'Home VPN set up. It connects by itself when you are away.',
    '' => '',
    _ => 'Home VPN: $s',
  };
}
