package org.fego;

import android.app.Activity;
import android.content.Intent;
import android.content.SharedPreferences;
import android.database.Cursor;
import android.net.Uri;
import android.os.Bundle;
import android.os.ParcelFileDescriptor;
import android.provider.OpenableColumns;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;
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
    private static final int OPEN = 20, SAVE = 21;

    @Override public void onCreate(Bundle state) {
        active = new WeakReference<>(this);
        byte[] key;
        try { key = storageKey(); } catch (Exception e) { key = new byte[0]; }
        configure(bytes(getFilesDir().getAbsolutePath()), key);
        Arrays.fill(key, (byte)0);
        super.onCreate(state);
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
