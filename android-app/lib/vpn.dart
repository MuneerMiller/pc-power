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

  /// The home network (e.g. 192.168.10.0/24), from the profile: how the app knows it is at home.
  static String homeLan = '';

  static Future<void> load() async {
    final p = await SharedPreferences.getInstance();
    auto = p.getBool('home_vpn_auto') ?? true;
    profileName = p.getString('home_vpn_name') ?? '';
    homeLan = p.getString('home_vpn_lan') ?? '';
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
      homeLan = lanFrom('${p['conf']}');
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString('home_vpn_name', profileName);
      await prefs.setString('home_vpn_lan', homeLan);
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
    await p.remove('home_vpn_lan');
    homeLan = '';
    status.value = '';
  }

  /// The home network from a profile's AllowedIPs: the route that is not the tunnel's own network.
  static String lanFrom(String conf) {
    final m = RegExp(r'^AllowedIPs\s*=\s*(.+)$', multiLine: true).firstMatch(conf);
    final addr = RegExp(r'^Address\s*=\s*([\d.]+)', multiLine: true).firstMatch(conf)?.group(1) ?? '';
    if (m == null) return '';
    for (final r in m.group(1)!.split(',').map((e) => e.trim())) {
      if (r.contains('/') && !inSubnet(addr, r) && r != '0.0.0.0/0') return r;
    }
    return '';
  }

  static int? _v4(String ip) {
    final p = ip.split('.');
    if (p.length != 4) return null;
    var n = 0;
    for (final x in p) {
      final v = int.tryParse(x);
      if (v == null || v < 0 || v > 255) return null;
      n = (n << 8) | v;
    }
    return n;
  }

  /// Whether [ip] is inside [cidr] (IPv4).
  static bool inSubnet(String ip, String cidr) {
    final parts = cidr.split('/');
    final a = _v4(ip.split('/').first), b = _v4(parts.first), bits = int.tryParse(parts.length > 1 ? parts[1] : '');
    if (a == null || b == null || bits == null || bits < 0 || bits > 32) return false;
    final mask = bits == 0 ? 0 : (0xFFFFFFFF << (32 - bits)) & 0xFFFFFFFF;
    return (a & mask) == (b & mask);
  }

  /// True when the phone's real (non-VPN) network has an address in the home network.
  static Future<bool?> onHomeNetwork() async {
    if (homeLan.isEmpty) return null;
    try {
      final addrs = (await _ch.invokeMethod<List<dynamic>>('addresses')) ?? [];
      return addrs.any((a) => inSubnet('$a', homeLan));
    } catch (_) {
      return null;
    }
  }

  static Timer? _debounce;

  /// Listens for the phone's network changing (home Wi-Fi to mobile data and back) while the app is
  /// open, and moves the VPN with it. [inForeground] stops it acting while the app is closed.
  static void follow({required bool Function() inForeground, required Future<bool> Function() atHome, required void Function() changed}) {
    _ch.setMethodCallHandler((call) async {
      if (call.method != 'networkChanged') return;
      _debounce?.cancel();
      _debounce = Timer(const Duration(seconds: 2), () async {
        if (!inForeground() || !auto) return;
        final home = await onHomeNetwork();
        if (up && home == true) {
          await disconnect(); // back home: talk to the PCs directly
        } else if (!up && home != true) {
          await ensure(atHome); // left home: connect
        }
        changed();
      });
    });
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
