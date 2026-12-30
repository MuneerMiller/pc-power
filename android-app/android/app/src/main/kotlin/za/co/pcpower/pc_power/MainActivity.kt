package za.co.pcpower.pc_power

import android.content.Intent
import android.os.Bundle
import io.flutter.embedding.android.FlutterFragmentActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel

class MainActivity : FlutterFragmentActivity() {
    /** "off" when the widget's Off button opened the app. The app takes it once and asks what to do. */
    private var widgetRequest: String? = null

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        widgetRequest = intent?.getStringExtra(EXTRA_REQUEST) ?: pairLink(intent)
    }

    /** A pairing link from the QR code on the PC, as "pair:<link>". */
    private fun pairLink(i: Intent?): String? {
        val d = i?.data ?: return null
        if (i.action != Intent.ACTION_VIEW || d.host != "muneermiller.github.io" || d.path?.startsWith("/pc-power/pair") != true) return null
        return "pair:$d"
    }

    private var netWatch: NetWatch? = null

    override fun onDestroy() {
        netWatch?.stop()
        // The app is being closed: never leave the home VPN running without it.
        if (isFinishing) HomeVpn.down(this, null)
        super.onDestroy()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        (intent.getStringExtra(EXTRA_REQUEST) ?: pairLink(intent))?.let { widgetRequest = it }
    }

    @Deprecated("Activity result API kept for VpnService.prepare")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode == HomeVpn.REQUEST_PERMISSION) HomeVpn.onPermissionResult(resultCode == RESULT_OK)
    }

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        val vpnChannel = MethodChannel(flutterEngine.dartExecutor.binaryMessenger, "pcpower/vpn")
        netWatch = NetWatch(this, vpnChannel).also { it.start() }
        vpnChannel.setMethodCallHandler { call, result ->
            when (call.method) {
                "prepare" -> HomeVpn.prepare(this, result)
                "up" -> HomeVpn.up(this, call.argument<String>("conf") ?: "", result)
                "down" -> HomeVpn.down(this, result)
                "state" -> HomeVpn.state(this, result)
                "addresses" -> result.success(netWatch?.addresses() ?: emptyList<String>())
                else -> result.notImplemented()
            }
        }
        MethodChannel(flutterEngine.dartExecutor.binaryMessenger, "pcpower/widget").setMethodCallHandler { call, result ->
            when (call.method) {
                // The app tells the widget when the chosen PC changed, so its label stays right.
                "refresh" -> {
                    WakeWidget.refresh(this)
                    result.success(null)
                }
                "takeRequest" -> {
                    result.success(widgetRequest)
                    widgetRequest = null
                }
                else -> result.notImplemented()
            }
        }
    }

    companion object {
        const val EXTRA_REQUEST = "pcpower_request"
    }
}
