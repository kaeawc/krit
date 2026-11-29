package fixtures.positive.slacklint;

import java.io.Serializable;

public class SerializableUsage implements Serializable {
  static class Nested implements Serializable {}

  static class Qualified implements java.io.Serializable {}

  static class Failure extends RuntimeException implements Serializable {}

  record Point(int x, int y) implements Serializable {}

  interface Marker extends Serializable, Comparable<Marker> {}
}
