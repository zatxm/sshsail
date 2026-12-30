package org.fego;

import android.app.Activity;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageInfo;
import android.content.pm.PackageInstaller;
import android.content.pm.PackageManager;
import android.database.Cursor;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.ParcelFileDescriptor;
import android.provider.OpenableColumns;
import android.provider.Settings;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;
import android.widget.Toast;
import java.io.File;
import java.io.FileInputStream;
import java.io.OutputStream;
import java.lang.ref.WeakReference;
import java.security.KeyStore;
import java.security.SecureRandom;
import java.util.Arrays;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

public final class SailActivity extends FegoActivity {
    private static WeakReference<SailActivity> active = new WeakReference<>(null);
    private static native void configure(byte[] dir, byte[] key);
    private static native void chosen(int fd, byte[] name);
    private static final int OPEN = 20, SAVE = 21, INSTALL = 22;
    private String pendingVersion;

    @Override public void onCreate(Bundle state) {
        active = new WeakReference<>(this);
        if (state != null) pendingVersion = state.getString("pendingVersion");
        byte[] key;
        try { key = storageKey(); } catch (Exception e) { key = new byte[0]; }
        configure(bytes(getFilesDir().getAbsolutePath()), key);
        Arrays.fill(key, (byte)0);
        super.onCreate(state);
    }

    private static boolean connected, serviceStarted;

    static void sessions(byte[] enabled) {
        SailActivity a = active.get();
        if (a == null) return;
        a.runOnUiThread(() -> {
            connected = enabled[0] != 0;
            a.updateSessions();
        });
    }

    @Override protected void onResume() {
        super.onResume();
        updateSessions();
    }

    private void updateSessions() {
        if (connected == serviceStarted) return;
        Intent intent = new Intent(this, Sessions.class);
        if (!connected) {
            stopService(intent);
            serviceStarted = false;
            return;
        }
        try {
            if (Build.VERSION.SDK_INT >= 26) startForegroundService(intent);
            else startService(intent);
            serviceStarted = true;
        } catch (IllegalStateException | SecurityException e) {
            // The handshake may finish after the app leaves the foreground. Retry on resume.
            android.util.Log.w("SshSail", "Session service unavailable", e);
        }
    }

    public static final class Sessions extends Service {
        @Override public android.os.IBinder onBind(Intent intent) { return null; }

        @Override public int onStartCommand(Intent intent, int flags, int id) {
            Notification.Builder notification;
            if (Build.VERSION.SDK_INT >= 26) {
                String channel = "sessions";
                getSystemService(NotificationManager.class).createNotificationChannel(
                        new NotificationChannel(channel, "远程会话", NotificationManager.IMPORTANCE_LOW));
                notification = new Notification.Builder(this, channel);
            } else {
                notification = new Notification.Builder(this).setPriority(Notification.PRIORITY_LOW);
            }
            Intent open = new Intent(this, SailActivity.class)
                    .addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            startForeground(1, notification.setSmallIcon(getApplicationInfo().icon)
                    .setContentTitle("SshSail").setContentText("远程会话已连接")
                    .setContentIntent(PendingIntent.getActivity(this, 0, open, PendingIntent.FLAG_IMMUTABLE))
                    .setOngoing(true).build());
            return START_NOT_STICKY;
        }
    }

    // Only the wrapped data key is persisted outside Android Keystore.
    private byte[] storageKey() throws Exception {
        String alias = "sshsail.mobile";
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        SharedPreferences prefs = getSharedPreferences("vault", MODE_PRIVATE);
        String saved = prefs.getString("key", null);
        Cipher box = Cipher.getInstance("AES/GCM/NoPadding");
        if (saved != null) {
            SecretKey key = (SecretKey) store.getKey(alias, null);
            byte[] iv = Base64.decode(prefs.getString("iv", ""), Base64.NO_WRAP);
            box.init(Cipher.DECRYPT_MODE, key, new GCMParameterSpec(128, iv));
            return box.doFinal(Base64.decode(saved, Base64.NO_WRAP));
        }
        KeyGenerator gen = KeyGenerator.getInstance("AES", "AndroidKeyStore");
        gen.init(new KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes("GCM").setEncryptionPaddings("NoPadding").setKeySize(256).build());
        box.init(Cipher.ENCRYPT_MODE, gen.generateKey());
        byte[] data = new byte[32];
        new SecureRandom().nextBytes(data);
        if (!prefs.edit().putString("key", Base64.encodeToString(box.doFinal(data), Base64.NO_WRAP))
                .putString("iv", Base64.encodeToString(box.getIV(), Base64.NO_WRAP)).commit())
            throw new java.io.IOException();
        return data;
    }

    static void browse(byte[] target) {
        SailActivity a = active.get();
        Uri uri = Uri.parse(new String(target, java.nio.charset.StandardCharsets.UTF_8));
        if (a == null || !"https".equals(uri.getScheme())) throw new IllegalStateException();
        a.startActivity(new Intent(Intent.ACTION_VIEW, uri));
    }

    @Override protected void onSaveInstanceState(Bundle state) {
        super.onSaveInstanceState(state);
        state.putString("pendingVersion", pendingVersion);
    }

    static void install(byte[] version) {
        SailActivity a = active.get();
        if (a == null) throw new IllegalStateException();
        a.runOnUiThread(() -> {
            a.pendingVersion = new String(version, java.nio.charset.StandardCharsets.UTF_8);
            if (a.needsPermission()) {
                try {
                    a.startActivityForResult(new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                            Uri.parse("package:" + a.getPackageName())), INSTALL);
                    return;
                } catch (RuntimeException ignored) {}
            }
            a.finishDownload();
        });
    }

    private boolean needsPermission() {
        return Build.VERSION.SDK_INT >= 26 && !getPackageManager().canRequestPackageInstalls();
    }

    private void finishDownload() {
        String version = pendingVersion;
        pendingVersion = null;
        File apk = new File(getFilesDir(), "update.apk");
        if (version == null || needsPermission()) {
            apk.delete();
            Toast.makeText(this, "未获得安装权限，更新已取消", Toast.LENGTH_LONG).show();
            return;
        }
        new Thread(() -> {
            PackageManager pm = getPackageManager();
            PackageInstaller installer = pm.getPackageInstaller();
            int id = -1;
            try {
                PackageInfo current = pm.getPackageInfo(getPackageName(), PackageManager.GET_SIGNATURES);
                PackageInfo next = pm.getPackageArchiveInfo(apk.getPath(), PackageManager.GET_SIGNATURES);
                if (next == null || !getPackageName().equals(next.packageName)
                        || !version.equals(next.versionName) || next.versionCode <= current.versionCode
                        || next.signatures == null || next.signatures.length == 0
                        || !Arrays.equals(current.signatures, next.signatures)) {
                    runOnUiThread(() -> Toast.makeText(this, "安装包版本或签名不匹配，已停止更新", Toast.LENGTH_LONG).show());
                    return;
                }
                PackageInstaller.SessionParams params = new PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL);
                params.setAppPackageName(getPackageName());
                id = installer.createSession(params);
                try (PackageInstaller.Session session = installer.openSession(id)) {
                    try (FileInputStream in = new FileInputStream(apk);
                         OutputStream out = session.openWrite("base.apk", 0, apk.length())) {
                        byte[] buf = new byte[65536];
                        for (int n; (n = in.read(buf)) > 0;) out.write(buf, 0, n);
                        session.fsync(out);
                    }
                    int flags = Build.VERSION.SDK_INT >= 31 ? PendingIntent.FLAG_MUTABLE : 0;
                    PendingIntent callback = PendingIntent.getBroadcast(this, id, new Intent(this, InstallResult.class), flags);
                    session.commit(callback.getIntentSender());
                    id = -1;
                }
            } catch (Exception e) {
                runOnUiThread(() -> Toast.makeText(this, "无法启动安装，请检查剩余空间和安装权限", Toast.LENGTH_LONG).show());
            } finally {
                apk.delete();
                if (id >= 0) installer.abandonSession(id);
            }
        }).start();
    }

    public static final class InstallResult extends BroadcastReceiver {
        @Override public void onReceive(Context context, Intent intent) {
            int status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE);
            if (status == PackageInstaller.STATUS_SUCCESS) return;
            if (status == PackageInstaller.STATUS_PENDING_USER_ACTION) {
                Intent confirm = intent.getParcelableExtra(Intent.EXTRA_INTENT);
                if (confirm != null) {
                    try {
                        context.startActivity(confirm.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
                        return;
                    } catch (RuntimeException ignored) {}
                }
            }
            String message = status == PackageInstaller.STATUS_FAILURE_ABORTED ? "已取消更新" :
                status == PackageInstaller.STATUS_FAILURE_STORAGE ? "存储空间不足" : "更新未完成，请重试";
            Toast.makeText(context, message, Toast.LENGTH_LONG).show();
        }
    }

    static void pick(byte[] suggested) {
        SailActivity a = active.get();
        if (a == null) { chosen(-2,null); return; }
        a.runOnUiThread(() -> {
            boolean save = suggested.length > 0;
            Intent i = new Intent(save ? Intent.ACTION_CREATE_DOCUMENT : Intent.ACTION_OPEN_DOCUMENT);
            i.addCategory(Intent.CATEGORY_OPENABLE);
            i.setType(save ? "application/octet-stream" : "*/*");
            if (save) i.putExtra(Intent.EXTRA_TITLE, new String(suggested, java.nio.charset.StandardCharsets.UTF_8));
            try { a.startActivityForResult(i, save ? SAVE : OPEN); }
            catch (RuntimeException ex) { chosen(-2,null); }
        });
    }

    @Override protected void onActivityResult(int code, int result, Intent data) {
        super.onActivityResult(code, result, data);
        if (code == INSTALL) { finishDownload(); return; }
        if (code != SAVE && code != OPEN) return;
        if (result != Activity.RESULT_OK || data == null) { chosen(-1,null); return; }
        Uri uri = data.getData();
        new Thread(() -> {
            try {
                if (!"content".equals(uri.getScheme())) throw new java.io.IOException();
                String name = "file";
                try (Cursor c = getContentResolver().query(uri,new String[]{OpenableColumns.DISPLAY_NAME},null,null,null)) {
                    if (c != null && c.moveToFirst() && !c.isNull(0)) name = c.getString(0);
                }
                try (ParcelFileDescriptor f = getContentResolver().openFileDescriptor(uri,code == SAVE ? "wt" : "r")) {
                    chosen(f.detachFd(),bytes(name));
                }
            } catch (Exception e) { chosen(-2,null); }
        }).start();
    }
}
