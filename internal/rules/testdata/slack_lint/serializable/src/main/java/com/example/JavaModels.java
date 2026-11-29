package com.example;

import java.io.Serializable;

public class JavaModels implements Serializable {
  static class Nested implements Serializable {}

  interface Serializable2 extends Serializable {}
}
