package fixtures.negative.slacklint;

import android.annotation.SuppressLint;
import android.os.Parcel;
import android.os.Parcelable;
import com.thirdparty.LibraryModel;
import java.io.Serializable;

public class SerializableUsage {
  static class Both implements Serializable, Parcelable {
    @Override
    public int describeContents() {
      return 0;
    }

    @Override
    public void writeToParcel(Parcel dest, int flags) {}
  }

  static class Wrapped extends LibraryModel implements Serializable {}

  interface Marker extends Serializable {}

  enum Color implements Serializable {
    RED
  }

  static class Failure extends RuntimeException {}

  @SuppressLint("SerializableUsage")
  static class LintSuppressed implements Serializable {}

  @SuppressWarnings("SerializableUsage")
  static class JavaSuppressed implements Serializable {}

  // static class InComment implements Serializable {}
  String text = "class InString implements Serializable";
}
