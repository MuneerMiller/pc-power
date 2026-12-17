// Runs against a PC Power core on this machine (see /tmp/vpn_live.sh): the home VPN handover.
import 'dart:io';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:pc_power/main.dart';
import 'package:pc_power/vpn.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  final code = Platform.environment['PCPOWER_LIVE_CODE'];
  final atHome = Platform.environment['PCPOWER_LIVE_HOME'] == '1';
  test('home VPN profile is handed over only at home, to one phone', skip: code == null, () async {
    HttpOverrides.global = null;
    SharedPreferences.setMockInitialValues({});
    FlutterSecureStorage.setMockInitialValues({});
    final p = await Api.pair('127.0.0.1', 8787, code!, deviceName: 'Phone A');
    Api.readToken = (_) async => p.token;
    final pc = Pc(id: 'x', name: p.name, host: '127.0.0.1', port: 8787, fp: p.fp, mac: 'aa:bb:cc:dd:ee:01');
    Store.pcs = [pc];
    if (!atHome) {
      await expectLater(Api.vpnProfile(pc), throwsA(isA<ApiError>().having((e) => e.message, 'message', contains('only handed over at home'))));
      await HomeVpn.fetchFrom(pc);
      expect(await HomeVpn.hasProfile, false);
      return;
    }
    await HomeVpn.fetchFrom(pc);
    expect(await HomeVpn.hasProfile, true);
    expect(HomeVpn.profileName, 'PC-Power-phone');
    expect(HomeVpn.homeLan, '127.0.0.0/8');
    final conf = await const FlutterSecureStorage().read(key: 'home_vpn_conf');
    expect(conf, contains('PresharedKey'));
    expect(conf, contains('AllowedIPs = 10.10.0.0/24, 127.0.0.0/8'));
    expect(conf, isNot(contains('0.0.0.0/0')));
    expect(conf, isNot(contains('DNS')));
    // A second phone gets nothing: the only profile belongs to the first.
    final p2 = await Api.pair('127.0.0.1', 8787, code, deviceName: 'Phone B');
    Api.readToken = (_) async => p2.token;
    final r = await Api.vpnProfile(pc);
    expect(r['profile'], isNull);
  });
}
