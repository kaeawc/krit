import java.io.InputStream;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import org.objectweb.asm.ClassReader;
import org.objectweb.asm.ClassVisitor;
import org.objectweb.asm.MethodVisitor;
import org.objectweb.asm.Opcodes;
import org.objectweb.asm.Type;

/**
 * Dumps the SDK's single-abstract-method interfaces and the removal methods Android Lint's ImplicitSamInstance check
 * (SamDetector) treats as removing an instance, as Go source. See regen-sam-tables.sh.
 *
 * <p>usage: GenSamTables android.jar
 */
public class GenSamTables {
  static String q(String s) { return "\"" + s.replace("\\", "\\\\").replace("\"", "\\\"") + "\""; }

  record Method(String name, String desc, int access) {}

  static class Cls {
    String name;
    int access;
    String[] interfaces;
    final List<Method> methods = new ArrayList<>();
  }

  static final Map<String, Cls> classes = new HashMap<>();

  /**
   * The abstract methods an interface has, its superinterfaces' included, as name+descriptor. A method the interface
   * itself declares with a body (a default) overrides an inherited abstract one.
   */
  static Set<String> abstractMethods(String name, Set<String> seen) {
    Set<String> out = new HashSet<>();
    Cls c = classes.get(name);
    if (c == null || !seen.add(name)) return out;
    if (c.interfaces != null) for (String i : c.interfaces) out.addAll(abstractMethods(i, seen));
    for (Method m : c.methods) {
      if ((m.access & Opcodes.ACC_STATIC) != 0) continue;
      // equals, hashCode and toString redeclared from Object do not count.
      boolean objectMethod = (m.name.equals("equals") && m.desc.equals("(Ljava/lang/Object;)Z"))
          || (m.name.equals("hashCode") && m.desc.equals("()I")) || (m.name.equals("toString") && m.desc.equals("()Ljava/lang/String;"));
      if ((m.access & Opcodes.ACC_ABSTRACT) == 0) {
        out.remove(m.name + m.desc);
      } else if (!objectMethod) {
        out.add(m.name + m.desc);
      }
    }
    return out;
  }

  static boolean isSam(String name) {
    Cls c = classes.get(name);
    return c != null && (c.access & Opcodes.ACC_INTERFACE) != 0 && (c.access & Opcodes.ACC_PUBLIC) != 0
        && abstractMethods(name, new HashSet<>()).size() == 1;
  }

  /** SamDetector's String.hasWordPrefix. */
  static boolean hasWordPrefix(String s, String prefix) {
    return s.startsWith(prefix) && (s.length() == prefix.length() || Character.isUpperCase(s.charAt(prefix.length())));
  }

  static boolean isRemoveMethodName(String s) {
    return hasWordPrefix(s, "remove") || hasWordPrefix(s, "unregister") || hasWordPrefix(s, "stop");
  }

  /** SamDetector.getPairedName. */
  static String pairedName(String m) {
    switch (m) {
      case "remove": case "removeAll": return "add";
      case "removeCallbacks": return "postDelayed";
      case "unregister": return "register";
      default:
        if (m.startsWith("remove")) return "add" + m.substring("remove".length());
        if (m.startsWith("unregister")) return m.substring(2);
        if (m.startsWith("stop")) return "start" + m.substring("stop".length());
        return "";
    }
  }

  static String dotted(String internal) { return internal.replace('/', '.').replace('$', '.'); }

  /** Lint's presentableText for a class type: its simple name, nested classes without their outer class. */
  static String presentable(String internal) {
    String s = internal.substring(internal.lastIndexOf('/') + 1);
    return s.substring(s.lastIndexOf('$') + 1);
  }

  public static void main(String[] args) throws Exception {
    try (ZipFile zip = new ZipFile(args[0])) {
      for (ZipEntry e : java.util.Collections.list(zip.entries())) {
        if (!e.getName().endsWith(".class")) continue;
        try (InputStream in = zip.getInputStream(e)) {
          Cls c = new Cls();
          new ClassReader(in).accept(new ClassVisitor(Opcodes.ASM9) {
            @Override public void visit(int v, int access, String name, String sig, String sup, String[] itf) {
              c.name = name;
              c.access = access;
              c.interfaces = itf;
            }
            @Override public MethodVisitor visitMethod(int access, String name, String desc, String sig, String[] ex) {
              c.methods.add(new Method(name, desc, access));
              return null;
            }
          }, ClassReader.SKIP_CODE);
          classes.put(c.name, c);
        }
      }
    }
    TreeMap<String, String> sams = new TreeMap<>();
    TreeMap<String, List<String>> removals = new TreeMap<>();
    for (Cls c : classes.values()) {
      if (isSam(c.name)) sams.put(dotted(c.name), presentable(c.name));
      if ((c.access & Opcodes.ACC_PUBLIC) == 0) continue;
      for (Method m : c.methods) {
        if ((m.access & (Opcodes.ACC_PUBLIC | Opcodes.ACC_PROTECTED)) == 0 || !isRemoveMethodName(m.name)) continue;
        Type[] params = Type.getArgumentTypes(m.desc);
        String paired = pairedName(m.name);
        boolean hasPaired = false;
        for (Method other : c.methods) hasPaired |= other.name.equals(paired);
        // isInstanceRemoval: a *Listener method, or one whose class declares the paired add method.
        if (!m.name.endsWith("Listener") && !hasPaired) continue;
        for (int i = 0; i < params.length; i++) {
          if (params[i].getSort() != Type.OBJECT || !isSam(params[i].getInternalName())) continue;
          removals.computeIfAbsent(m.name, k -> new ArrayList<>()).add(String.format(
              "{Class: %s, Params: %d, Param: %d, Sam: %s}", q(dotted(c.name)), params.length, i, q(dotted(params[i].getInternalName()))));
        }
      }
    }
    StringBuilder sb = new StringBuilder();
    sb.append("// Code generated by tools/lintdata/regen-sam-tables.sh from the SDK's android.jar. DO NOT EDIT.\n\n");
    sb.append("package rules\n\n");
    sb.append("// lintSamInterfaces maps each single-abstract-method interface of the SDK to the name Lint prints for it.\n");
    sb.append("var lintSamInterfaces = map[string]string{\n");
    sams.forEach((k, v) -> sb.append("\t").append(q(k)).append(": ").append(q(v)).append(",\n"));
    sb.append("}\n\n");
    sb.append("// lintSamRemovals maps a method name to the SDK methods of that name that ImplicitSamInstance treats as removing\n");
    sb.append("// an instance, with the position and type of each functional-interface parameter.\n");
    sb.append("var lintSamRemovals = map[string][]lintSamRemoval{\n");
    removals.forEach((k, v) -> {
      sb.append("\t").append(q(k)).append(": {\n");
      v.stream().sorted().distinct().forEach(s -> sb.append("\t\t").append(s).append(",\n"));
      sb.append("\t},\n");
    });
    sb.append("}\n");
    System.out.print(sb);
  }
}
