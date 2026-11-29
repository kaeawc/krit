package j;

import android.widget.*;

// Runnable is java.lang.Runnable (no on-demand package declares one), not the Kotlin k.Runnable, an ImageView.
public class B implements Runnable {
  public void run() {}
}
