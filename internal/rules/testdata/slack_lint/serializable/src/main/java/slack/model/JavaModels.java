package slack.model;

import java.io.Serializable;

public class JavaModels implements Serializable {
  static class Nested implements Serializable {}

  interface JavaMarker extends Serializable {}

  enum JavaColor implements Serializable {
    RED
  }
}
