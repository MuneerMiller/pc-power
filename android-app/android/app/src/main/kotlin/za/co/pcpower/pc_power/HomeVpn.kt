package za.co.pcpower.pc_power

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.net.VpnService
import android.os.Handler
import android.os.Looper
import com.wireguard.android.backend.GoBackend
import com.wireguard.android.backend.Tunnel
import com.wireguard.config.Config
import io.flutter.plugin.common.MethodChannel
import java.util.concurrent.Executors

/**
 * The home VPN: a WireGuard tunnel to the user's own router, using WireGuard's official Android library
 * (com.wireguard.android:tunnel, Apache-2.0). The app brings it up by itself when it opens away from
 * home and takes it down again when it is closed. Only the home network goes through it; the rest of
 * the phone's internet use does not.
 */
object HomeVpn {
    private const val NAME = "pcpower-home"
    const val REQUEST_PERMISSION = 7341

    private var backend: GoBackend? = null
    private val worker = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    private var pendingPermission: MethodChannel.Result? = null

    private val tunnel = object : Tunnel {
        override fun getName() = NAME
        override fun onStateChange(newState: Tunnel.State) {}
    }

    private fun backend(context: Context): GoBackend =
        backend ?: GoBackend(context.applicationContext).also { backend = it }

    /** Android asks the user once to allow the app to make a VPN connection. True when allowed. */
    fun prepare(activity: Activity, result: MethodChannel.Result) {
        val intent: Intent? = VpnService.prepare(activity)
        if (intent == null) {
            result.success(true)
            return
        }
        pendingPermission?.success(false)
        pendingPermission = result
        activity.startActivityForResult(intent, REQUEST_PERMISSION)
    }

    fun onPermissionResult(granted: Boolean) {
        pendingPermission?.success(granted)
        pendingPermission = null
    }

    fun up(context: Context, conf: String, result: MethodChannel.Result) {
        if (VpnService.prepare(context) != null) {
            result.error("permission", "Android has not allowed PC Power to connect to the home VPN yet.", null)
            return
        }
        worker.execute {
            try {
                val config = Config.parse(conf.byteInputStream())
                val b = backend(context)
                // Reconnect cleanly if a tunnel with another profile is still up.
                if (b.getState(tunnel) == Tunnel.State.UP) b.setState(tunnel, Tunnel.State.DOWN, null)
                b.setState(tunnel, Tunnel.State.UP, config)
                main.post { result.success("up") }
            } catch (e: Exception) {
                main.post { result.error("failed", e.message ?: e.javaClass.simpleName, null) }
            }
        }
    }

    fun down(context: Context, result: MethodChannel.Result?) {
        worker.execute {
            try {
                backend(context).setState(tunnel, Tunnel.State.DOWN, null)
            } catch (_: Exception) {
                // already down
            }
            main.post { result?.success("down") }
        }
    }

    fun state(context: Context, result: MethodChannel.Result) {
        worker.execute {
            val s = try {
                backend(context).getState(tunnel)
            } catch (_: Exception) {
                Tunnel.State.DOWN
            }
            main.post { result.success(if (s == Tunnel.State.UP) "up" else "down") }
        }
    }
}
