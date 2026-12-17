package za.co.pcpower.pc_power

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.os.Handler
import android.os.Looper
import io.flutter.plugin.common.MethodChannel
import java.net.Inet4Address

/**
 * Tells the app when the phone's real (non-VPN) network changes, for example from home Wi-Fi to
 * mobile data, so the home VPN can follow: on when you leave home with the app open, off when you
 * get back. Needs no location permission: it only looks at the phone's own addresses.
 */
class NetWatch(private val context: Context, private val channel: MethodChannel) {
    private val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
    private val main = Handler(Looper.getMainLooper())
    private var registered = false

    private val callback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) = changed()
        override fun onLost(network: Network) = changed()
        override fun onLinkPropertiesChanged(network: Network, lp: LinkProperties) = changed()
    }

    private fun changed() {
        main.post { channel.invokeMethod("networkChanged", null) }
    }

    fun start() {
        if (registered) return
        // A plain request excludes VPN networks, so the app's own tunnel does not count as a change.
        val request = NetworkRequest.Builder().addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET).build()
        try {
            cm.registerNetworkCallback(request, callback)
            registered = true
        } catch (_: Exception) {
        }
    }

    fun stop() {
        if (!registered) return
        try {
            cm.unregisterNetworkCallback(callback)
        } catch (_: Exception) {
        }
        registered = false
    }

    /** The phone's own IPv4 addresses on its real networks, as "a.b.c.d/prefix". */
    @Suppress("DEPRECATION")
    fun addresses(): List<String> {
        val out = mutableListOf<String>()
        for (n in cm.allNetworks) {
            val caps = cm.getNetworkCapabilities(n) ?: continue
            if (caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) continue
            val lp = cm.getLinkProperties(n) ?: continue
            for (la in lp.linkAddresses) {
                if (la.address is Inet4Address) out.add("${la.address.hostAddress}/${la.prefixLength}")
            }
        }
        return out
    }
}
