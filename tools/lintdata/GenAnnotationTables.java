import java.io.InputStream;
import java.nio.file.Paths;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import javax.xml.parsers.DocumentBuilderFactory;
import org.objectweb.asm.AnnotationVisitor;
import org.objectweb.asm.ClassReader;
import org.objectweb.asm.ClassVisitor;
import org.objectweb.asm.FieldVisitor;
import org.objectweb.asm.MethodVisitor;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.Type;
import org.w3c.dom.Element;
import org.w3c.dom.NodeList;

/**
 * Dumps the library and SDK annotations that Android Lint's RequiresFeature, RequiresWindowSdk and HalfFloat checks
 * read, as Go source. See regen-annotation-tables.sh.
 *
 * <p>usage: GenAnnotationTables webkit-annotations.xml webkit-classes.jar window-classes.jar sdk-util-annotations.xml
 * android.jar
 */
public class GenAnnotationTables {
  static String q(String s) { return "\"" + s.replace("\\", "\\\\").replace("\"", "\\\"") + "\""; }

  /** A member of a class in a jar: its access flags and parameter count. */
  record Member(String cls, String name, int access, int params) {}

  /** Reads every method of the jar's classes, keyed by "dotted.Class name". */
  static Map<String, List<Member>> methods(String jar) throws Exception {
    Map<String, List<Member>> out = new TreeMap<>();
    try (ZipFile zip = new ZipFile(jar)) {
      for (ZipEntry e : java.util.Collections.list(zip.entries())) {
        if (!e.getName().endsWith(".class")) continue;
        try (InputStream in = zip.getInputStream(e)) {
          new ClassReader(in).accept(new ClassVisitor(Opcodes.ASM9) {
            String cls;
            @Override public void visit(int v, int access, String name, String sig, String sup, String[] itf) {
              cls = name.replace('/', '.').replace('$', '.');
            }
            @Override public MethodVisitor visitMethod(int access, String name, String desc, String sig, String[] ex) {
              out.computeIfAbsent(cls + " " + name, k -> new ArrayList<>())
                  .add(new Member(cls, name, access, Type.getArgumentTypes(desc).length));
              return null;
            }
          }, ClassReader.SKIP_CODE);
        }
      }
    }
    return out;
  }

  /** Reads the String constants of one class in the jar. */
  static Map<String, String> constants(String jar, String internalName) throws Exception {
    Map<String, String> out = new TreeMap<>();
    try (ZipFile zip = new ZipFile(jar); InputStream in = zip.getInputStream(zip.getEntry(internalName + ".class"))) {
      new ClassReader(in).accept(new ClassVisitor(Opcodes.ASM9) {
        @Override public FieldVisitor visitField(int access, String name, String desc, String sig, Object value) {
          if ((access & Opcodes.ACC_PUBLIC) != 0 && value instanceof String s) out.put(name, s);
          return null;
        }
      }, 0);
    }
    return out;
  }

  static List<Element> items(String xml) throws Exception {
    // External annotations need no DOCTYPE; refuse one, and any external entity, so a hostile file cannot read others.
    DocumentBuilderFactory factory = DocumentBuilderFactory.newInstance();
    factory.setFeature("http://apache.org/xml/features/disallow-doctype-decl", true);
    factory.setFeature("http://xml.org/sax/features/external-general-entities", false);
    factory.setFeature("http://xml.org/sax/features/external-parameter-entities", false);
    factory.setXIncludeAware(false);
    factory.setExpandEntityReferences(false);
    NodeList nodes = factory.newDocumentBuilder().parse(Paths.get(xml).toFile()).getElementsByTagName("item");
    List<Element> out = new ArrayList<>();
    for (int i = 0; i < nodes.getLength(); i++) out.add((Element) nodes.item(i));
    return out;
  }

  static Element annotation(Element item, String name) {
    NodeList as = item.getElementsByTagName("annotation");
    for (int i = 0; i < as.getLength(); i++) {
      Element a = (Element) as.item(i);
      if (a.getAttribute("name").equals(name)) return a;
    }
    return null;
  }

  static String val(Element annotation, String name) {
    NodeList vs = annotation.getElementsByTagName("val");
    for (int i = 0; i < vs.getLength(); i++) {
      Element v = (Element) vs.item(i);
      if (v.getAttribute("name").equals(name)) return v.getAttribute("val").replaceAll("^\"|\"$", "");
    }
    return null;
  }

  /** The parameter count of an external-annotations signature like `void f(int, java.lang.String)`. */
  static int arity(String sig) {
    String args = sig.substring(sig.indexOf('(') + 1, sig.lastIndexOf(')')).trim();
    if (args.isEmpty()) return 0;
    int depth = 0, n = 1;
    for (char c : args.toCharArray()) {
      if (c == '<') depth++;
      else if (c == '>') depth--;
      else if (c == ',' && depth == 0) n++;
    }
    return n;
  }

  /** The method name of an external-annotations signature: the word before `(`. */
  static String methodName(String sig) {
    String head = sig.substring(0, sig.indexOf('(')).trim();
    return head.substring(head.lastIndexOf(' ') + 1);
  }

  public static void main(String[] args) throws Exception {
    StringBuilder sb = new StringBuilder();
    sb.append("// Code generated by tools/lintdata/regen-annotation-tables.sh from androidx.webkit, androidx.window and the\n");
    sb.append("// Android SDK's annotations. DO NOT EDIT.\n\n");
    sb.append("package rules\n\n");

    // RequiresFeature: androidx.webkit ships the annotation (SOURCE retention) in its external annotations.
    Map<String, List<Member>> webkit = methods(args[1]);
    TreeMap<String, List<String>> features = new TreeMap<>();
    for (Element item : items(args[0])) {
      Element a = annotation(item, "androidx.annotation.RequiresFeature");
      if (a == null) continue;
      String name = item.getAttribute("name");
      int space = name.indexOf(' ');
      String cls = space < 0 ? name : name.substring(0, space);
      String member = "*";
      int params = -1;
      boolean isStatic = false;
      if (space >= 0) {
        String sig = name.substring(space + 1);
        if (!sig.contains("(") || sig.matches(".*\\) \\d+$")) continue; // fields and parameters are not called
        member = methodName(sig);
        params = arity(sig);
        if (member.equals(cls.substring(cls.lastIndexOf('.') + 1))) member = "<init>";
        for (Member m : webkit.getOrDefault(cls + " " + member, List.of())) {
          if (m.params() == params) isStatic = (m.access() & Opcodes.ACC_STATIC) != 0;
        }
      }
      features.computeIfAbsent(member, k -> new ArrayList<>()).add(String.format(
          "{Class: %s, Params: %d, Static: %b, Feature: %s, Enforcement: %s}",
          q(cls), params, isStatic, q(val(a, "name")), q(val(a, "enforcement"))));
    }
    sb.append("// lintRequiresFeatureAPIs maps a method name (`<init>` for a constructor, `*` for every method of an annotated\n");
    sb.append("// class) to the androidx.webkit APIs annotated @RequiresFeature under that name.\n");
    sb.append("var lintRequiresFeatureAPIs = map[string][]lintFeatureAPI{\n");
    features.forEach((k, v) -> {
      sb.append("\t").append(q(k)).append(": {\n");
      for (String s : v) sb.append("\t\t").append(s).append(",\n");
      sb.append("\t},\n");
    });
    sb.append("}\n\n");

    sb.append("// lintWebViewFeatureValues maps an androidx.webkit.WebViewFeature constant to its value.\n");
    sb.append("var lintWebViewFeatureValues = map[string]string{\n");
    constants(args[1], "androidx/webkit/WebViewFeature").forEach((k, v) ->
        sb.append("\t").append(q(k)).append(": ").append(q(v)).append(",\n"));
    sb.append("}\n\n");

    // The SDK's feature names, which a @RequiresFeature checked with PackageManager#hasSystemFeature uses.
    sb.append("// lintPackageManagerFeatures maps an android.content.pm.PackageManager FEATURE_ constant to its value.\n");
    sb.append("var lintPackageManagerFeatures = map[string]string{\n");
    constants(args[4], "android/content/pm/PackageManager").forEach((k, v) -> {
      if (k.startsWith("FEATURE_")) sb.append("\t").append(q(k)).append(": ").append(q(v)).append(",\n");
    });
    sb.append("}\n\n");

    // RequiresWindowSdk: androidx.window keeps @RequiresWindowSdkExtension (BINARY retention) in its class files.
    TreeMap<String, List<String>> window = new TreeMap<>();
    try (ZipFile zip = new ZipFile(args[2])) {
      for (ZipEntry e : java.util.Collections.list(zip.entries())) {
        if (!e.getName().endsWith(".class")) continue;
        try (InputStream in = zip.getInputStream(e)) {
          new ClassReader(in).accept(new ClassVisitor(Opcodes.ASM9) {
            String cls;
            boolean visible;
            @Override public void visit(int v, int access, String name, String sig, String sup, String[] itf) {
              cls = name.replace('/', '.').replace('$', '.');
              visible = (access & Opcodes.ACC_PUBLIC) != 0 && (access & Opcodes.ACC_SYNTHETIC) == 0;
            }
            AnnotationVisitor version(String member, boolean isStatic, int params) {
              return new AnnotationVisitor(Opcodes.ASM9) {
                @Override public void visit(String name, Object value) {
                  if (visible && name.equals("version")) {
                    window.computeIfAbsent(member, k -> new ArrayList<>()).add(String.format(
                        "{Class: %s, Params: %d, Static: %b, Version: %d}", q(cls), params, isStatic, (Integer) value));
                  }
                }
              };
            }
            @Override public AnnotationVisitor visitAnnotation(String desc, boolean runtime) {
              return desc.equals("Landroidx/window/RequiresWindowSdkExtension;") ? version("*", false, -1) : null;
            }
            @Override public MethodVisitor visitMethod(int access, String name, String desc, String sig, String[] ex) {
              // Kotlin's synthetic `get…$annotations` holders and module-internal (`…$window_release`) members are
              // not callable from an app.
              if ((access & (Opcodes.ACC_PUBLIC | Opcodes.ACC_PROTECTED)) == 0 || name.contains("$")) return null;
              boolean isStatic = (access & Opcodes.ACC_STATIC) != 0;
              int params = Type.getArgumentTypes(desc).length;
              return new MethodVisitor(Opcodes.ASM9) {
                @Override public AnnotationVisitor visitAnnotation(String d, boolean runtime) {
                  return d.equals("Landroidx/window/RequiresWindowSdkExtension;") ? version(name, isStatic, params) : null;
                }
              };
            }
          }, ClassReader.SKIP_CODE);
        }
      }
    }
    sb.append("// lintWindowSdkAPIs maps a method name (`<init>` for a constructor, `*` for an annotated class) to the\n");
    sb.append("// androidx.window APIs annotated @RequiresWindowSdkExtension under that name.\n");
    sb.append("var lintWindowSdkAPIs = map[string][]lintWindowSdkAPI{\n");
    window.forEach((k, v) -> {
      sb.append("\t").append(q(k)).append(": {\n");
      v.stream().sorted().distinct().forEach(s -> sb.append("\t\t").append(s).append(",\n"));
      sb.append("\t},\n");
    });
    sb.append("}\n\n");

    // HalfFloat: the SDK annotates android.util.Half in its external annotations.
    TreeMap<String, List<String>> half = new TreeMap<>();
    List<String> halfConstants = new ArrayList<>();
    for (Element item : items(args[3])) {
      if (annotation(item, "androidx.annotation.HalfFloat") == null) continue;
      String name = item.getAttribute("name");
      if (!name.startsWith("android.util.Half ")) continue;
      String sig = name.substring("android.util.Half ".length());
      if (!sig.contains("(")) {
        halfConstants.add(sig);
        continue;
      }
      String member = methodName(sig);
      if (member.equals("Half")) member = "<init>";
      int params = arity(sig);
      // A trailing index names an annotated parameter; otherwise the method's return value is annotated.
      String param = sig.matches(".*\\) \\d+$") ? sig.substring(sig.lastIndexOf(' ') + 1) : "-1";
      half.computeIfAbsent(member, k -> new ArrayList<>()).add(String.format("{Params: %d, Param: %s}", params, param));
    }
    sb.append("// lintHalfAPIs maps an android.util.Half method name (`<init>` for a constructor) to its @HalfFloat\n");
    sb.append("// positions: Param is the index of a half-float parameter, or -1 for a half-float return value.\n");
    sb.append("var lintHalfAPIs = map[string][]lintHalfAPI{\n");
    half.forEach((k, v) -> {
      sb.append("\t").append(q(k)).append(": {");
      sb.append(String.join(", ", v));
      sb.append("},\n");
    });
    sb.append("}\n\n");
    sb.append("// lintHalfConstants lists the android.util.Half constants annotated @HalfFloat.\n");
    sb.append("var lintHalfConstants = map[string]bool{\n");
    halfConstants.stream().sorted().forEach(c -> sb.append("\t").append(q(c)).append(": true,\n"));
    sb.append("}\n");

    System.out.print(sb);
  }
}
