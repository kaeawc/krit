package dev.jasonpearson.krit.gradle;

import java.io.File;
import java.util.Collection;
import java.util.List;
import java.util.Set;
import org.gradle.api.Plugin;
import org.gradle.api.Project;
import org.gradle.api.Action;
import org.gradle.api.DefaultTask;
import org.gradle.api.file.Directory;
import org.gradle.api.file.DirectoryProperty;
import org.gradle.api.tasks.OutputDirectory;
import org.gradle.api.tasks.TaskAction;
import org.gradle.api.tasks.TaskProvider;
import org.gradle.api.file.RegularFile;
import org.gradle.api.provider.ListProperty;
import org.gradle.api.provider.Property;
import org.gradle.api.provider.Provider;

/** Minimal Android-shaped plugin for TestKit's plugin-ID and model export tests. */
public class FakeAndroidPlugin implements Plugin<Project> {
    // Mirrors AndroidArtifacts.ArtifactType.R_CLASS_JAR = "r-class-jar" in AGP 8.8.0-alpha09.
    public static final String DEPENDENCY_R_CLASS_JAR_ARTIFACT_TYPE = "r-class-jar";
    /** Mirrors org.jetbrains.kotlin.gradle.dsl.KotlinVersion: the "2.0" spelling is getVersion(). */
    public static class FakeKotlinVersion {
        private final String version;
        public FakeKotlinVersion(String version) { this.version = version; }
        public String getVersion() { return version; }
        @Override public String toString() { return "KOTLIN_" + version.replace('.', '_'); }
    }
    public static class CompilerOptions {
        private final Property<String> jvmTarget;
        private final Property<FakeKotlinVersion> languageVersion;
        private final Property<FakeKotlinVersion> apiVersion;
        private final ListProperty<String> optIn;
        private final ListProperty<String> freeCompilerArgs;
        private final Property<Boolean> progressiveMode;
        public CompilerOptions(Project project) {
            jvmTarget = project.getObjects().property(String.class);
            jvmTarget.set("17");
            languageVersion = project.getObjects().property(FakeKotlinVersion.class);
            apiVersion = project.getObjects().property(FakeKotlinVersion.class);
            optIn = project.getObjects().listProperty(String.class);
            freeCompilerArgs = project.getObjects().listProperty(String.class);
            progressiveMode = project.getObjects().property(Boolean.class);
            // Kotlin settings are only configured when a test asks for them, so the
            // other fixtures keep exercising the "nothing configured" export.
            if (project.hasProperty("fakeKotlinOptions")) {
                languageVersion.set(new FakeKotlinVersion("1.9"));
                apiVersion.set(new FakeKotlinVersion("1.8"));
                optIn.add("kotlin.RequiresOptIn");
                optIn.add("com.example.Experimental");
                freeCompilerArgs.addAll("-Xcontext-parameters", "-Xexplicit-backing-fields");
                progressiveMode.set(true);
            }
        }
        public Property<String> getJvmTarget() { return jvmTarget; }
        public Property<FakeKotlinVersion> getLanguageVersion() { return languageVersion; }
        public Property<FakeKotlinVersion> getApiVersion() { return apiVersion; }
        public ListProperty<String> getOptIn() { return optIn; }
        public ListProperty<String> getFreeCompilerArgs() { return freeCompilerArgs; }
        public Property<Boolean> getProgressiveMode() { return progressiveMode; }
    }
    /** Mirrors KotlinTopLevelExtension.getCoreLibrariesVersion(). */
    public static class FakeKotlinExtension {
        // User-overridable and here pinned below the plugin version, as in real builds.
        public String getCoreLibrariesVersion() { return "2.0.0"; }
    }
    /** Mirrors org.jetbrains.kotlin.gradle.plugin.SubpluginOption: a key and a lazily computed value. */
    public static class FakeSubpluginOption {
        private final String key;
        private final String value;
        public FakeSubpluginOption(String key, String value) { this.key = key; this.value = value; }
        public String getKey() { return key; }
        public String getValue() { return value; }
    }
    /** Mirrors org.jetbrains.kotlin.gradle.plugin.CompilerPluginConfig.allOptions(). */
    public static class FakeCompilerPluginConfig {
        private final java.util.Map<String, List<FakeSubpluginOption>> options = new java.util.LinkedHashMap<>();
        public java.util.Map<String, List<FakeSubpluginOption>> allOptions() { return options; }
    }
    public static class CompileKotlin extends DefaultTask {
        private final CompilerOptions compilerOptions = new CompilerOptions(getProject());
        private final org.gradle.api.file.ConfigurableFileCollection pluginClasspath = getProject().getObjects().fileCollection();
        private final ListProperty<FakeCompilerPluginConfig> pluginOptions =
                getProject().getObjects().listProperty(FakeCompilerPluginConfig.class);
        public CompileKotlin() {
            // Mirrors AbstractKotlinCompile.getPluginClasspath()/getPluginOptions() in KGP 2.x: the applied plugins
            // after KGP's own scripting support.
            if (getProject().hasProperty("fakeCompilerPlugins")) {
                pluginClasspath.from(
                        getProject().file("plugins/kotlin-scripting-compiler-embeddable-2.4.21.jar"),
                        getProject().file("plugins/kotlin-serialization-compiler-plugin-embeddable-2.4.21.jar"));
                if (getProject().hasProperty("fakeComposePlugin")) {
                    pluginClasspath.from(getProject().file("plugins/kotlin-compose-compiler-plugin-embeddable-2.4.21.jar"));
                }
                FakeCompilerPluginConfig config = new FakeCompilerPluginConfig();
                config.allOptions().put("org.jetbrains.kotlinx.serialization",
                        List.of(new FakeSubpluginOption("disableIntrinsic", "true")));
                config.allOptions().put("org.jetbrains.kotlin.allopen",
                        List.of(new FakeSubpluginOption("annotation", "a.Open"), new FakeSubpluginOption("annotation", "b.Open")));
                pluginOptions.add(config);
            }
        }
        public CompilerOptions getCompilerOptions() { return compilerOptions; }
        public org.gradle.api.file.ConfigurableFileCollection getPluginClasspath() { return pluginClasspath; }
        public ListProperty<FakeCompilerPluginConfig> getPluginOptions() { return pluginOptions; }
    }
    public static class Dirs {
        private final Set<File> dirs;
        public Dirs(File dir) { dirs = Set.of(dir); }
        public Set<File> getSrcDirs() { return dirs; }
    }

    public static class Source {
        private final Dirs java;
        private final Dirs kotlin;
        public Source(File root, String name) {
            java = new Dirs(new File(root, "src/" + name + "/java"));
            kotlin = new Dirs(new File(root, "src/" + name + "/kotlin"));
        }
        public Dirs getJava() { return java; }
        public Dirs getKotlin() { return kotlin; }
    }

    public static class Sources {
        private final File root;
        /** Source sets declared besides the default ones (-PfakeFlavorDimensions, -PfakeVariantFlavors). */
        final Set<String> extra = new java.util.HashSet<>();
        public Sources(File root) { this.root = root; }
        public Source findByName(String name) {
            // Mirrors BaseExtension.getSourceSets().findByName in AGP 8.8.0-alpha09.
            return Set.of("main", "debug", "release", "test", "testDebug", "testStaging",
                    "androidTest", "androidTestDebug", "androidTestStaging").contains(name) || extra.contains(name)
                    ? new Source(root, name) : null;
        }
        public Source getByName(String name) {
            Source source = findByName(name);
            if (source == null) throw new IllegalArgumentException(name);
            return source;
        }
    }

    /** Mirrors testOptions.unitTests.isIncludeAndroidResources (-PfakeIncludeAndroidResources). */
    public static class UnitTests {
        private boolean includeAndroidResources;
        UnitTests(boolean includeAndroidResources) { this.includeAndroidResources = includeAndroidResources; }
        public boolean isIncludeAndroidResources() { return includeAndroidResources; }
        public void setIncludeAndroidResources(boolean value) { includeAndroidResources = value; }
    }
    public static class TestOptions {
        private final UnitTests unitTests;
        TestOptions(boolean includeAndroidResources) { unitTests = new UnitTests(includeAndroidResources); }
        public UnitTests getUnitTests() { return unitTests; }
    }
    /** Mirrors AGP 8.7.3's LibraryAndroidResources, which has no enable property. */
    public static class Agp8AndroidResources {}
    /** Mirrors AGP 9.5.3's LibraryAndroidResources.getEnable(). */
    public static class AndroidResources extends Agp8AndroidResources {
        private boolean enable;
        AndroidResources(boolean enable) { this.enable = enable; }
        public boolean getEnable() { return enable; }
        public void setEnable(boolean value) { enable = value; }
    }
    /**
     * Mirrors LibraryBuildFeatures.getAndroidResources(): AGP 8.7.3 stores a nullable Boolean, null
     * until set; AGP 9.5.3's LibraryBuildFeaturesImpl reads and writes androidResources.enable.
     */
    public static class BuildFeatures {
        private final AndroidResources agp9;
        private Boolean androidResources;
        BuildFeatures(AndroidResources agp9, Boolean androidResources) { this.agp9 = agp9; this.androidResources = androidResources; }
        public Boolean getAndroidResources() { return agp9 != null ? Boolean.valueOf(agp9.getEnable()) : androidResources; }
        public void setAndroidResources(Boolean value) {
            if (agp9 != null) agp9.setEnable(value);
            else androidResources = value;
        }
    }

    /** Mirrors a BuildType: getName(). */
    public static class BuildType {
        private final String name;
        BuildType(String name) { this.name = name; }
        public String getName() { return name; }
    }

    /** Mirrors a ProductFlavor: getName(). */
    public static class ProductFlavor {
        private final String name;
        ProductFlavor(String name) { this.name = name; }
        public String getName() { return name; }
    }

    public static class Android {
        private final Sources sources;
        private final String targetProjectPath;
        private final TestOptions testOptions;
        private final Agp8AndroidResources androidResources;
        private final BuildFeatures buildFeatures;
        /** -PfakeNoResources turns resources off; -PfakeAgp8Dsl gives AGP 8.7.3's resources DSL. */
        public Android(File root, String targetProjectPath, boolean includeAndroidResources, boolean resources, boolean agp8) {
            sources = new Sources(root);
            this.targetProjectPath = targetProjectPath;
            testOptions = new TestOptions(includeAndroidResources);
            if (agp8) {
                androidResources = new Agp8AndroidResources();
                buildFeatures = new BuildFeatures(null, resources ? null : Boolean.FALSE);
            } else {
                AndroidResources agp9 = new AndroidResources(resources);
                androidResources = agp9;
                buildFeatures = new BuildFeatures(agp9, null);
            }
        }
        public Sources getSourceSets() { return sources; }
        /** Mirrors CommonExtension.getBuildTypes(): named build types; -PfakeFlavors adds a baseline-profile one. */
        public List<BuildType> getBuildTypes() {
            return (flavors ? List.of("benchmarkRelease", "debug", "release") : List.of("debug", "release"))
                    .stream().map(BuildType::new).toList();
        }
        /** Set for -PfakeFlavors and -PfakeTwoDimensions, whose variants include a benchmarkRelease build type. */
        boolean flavors;
        /** The declared product flavors, in flavor-dimension order. */
        List<String> productFlavors = List.of();
        /** Mirrors CommonExtension.getProductFlavors(): named product flavors. */
        public List<ProductFlavor> getProductFlavors() { return productFlavors.stream().map(ProductFlavor::new).toList(); }
        public TestOptions getTestOptions() { return testOptions; }
        public Agp8AndroidResources getAndroidResources() { return androidResources; }
        public BuildFeatures getBuildFeatures() { return buildFeatures; }
        /** AGP's resources setting: an unset AGP 8.x value falls back to the library default property. */
        boolean resourcesEnabled(Project project) {
            Boolean value = buildFeatures.getAndroidResources();
            if (value != null) return value;
            Object fallback = project.findProperty("android.library.defaults.buildfeatures.androidresources");
            return fallback == null || Boolean.parseBoolean(fallback.toString());
        }
        // Mirrors TestExtension.getTargetProjectPath() in AGP 8.x/9.x (null until configured).
        public String getTargetProjectPath() { return targetProjectPath; }
    }

    /** True for a project listed in -PfakeTestModules: com.android.test's layout, with only main and no test components. */
    static boolean isTestModule(Project project) {
        Object modules = project.findProperty("fakeTestModules");
        return modules != null && List.of(modules.toString().split(",")).contains(project.getName());
    }

    public static class Sdk {
        private final Provider<List<RegularFile>> boot;
        public Sdk(Project project) {
            boot = project.provider(() -> List.of(project.getLayout().getProjectDirectory().file("android.jar")));
        }
        // Mirrors SdkComponents.getBootClasspath() in gradle-api:8.8.0-alpha09.
        public Provider<List<RegularFile>> getBootClasspath() { return boot; }
    }

    /** Mirrors VariantSelector in AGP 8.x/9.x. */
    public static class Selector { public Selector all() { return this; } }

    /** Mirrors SourceDirectories.Flat: getAll() is every root, generated ones with their producer tasks. */
    public static class Directories {
        private final Provider<List<Directory>> all;
        public Directories(Provider<List<Directory>> all) { this.all = all; }
        public Provider<List<Directory>> getAll() { return all; }
    }
    /**
     * Mirrors SourceDirectories.Layered: getStatic() is each source set's directories, lowest priority first;
     * getAll() adds the generated ones.
     */
    public static class Layered {
        private final Provider<List<Collection<Directory>>> staticDirs;
        private final Provider<List<Collection<Directory>>> all;
        public Layered(Provider<List<Collection<Directory>>> staticDirs, Provider<List<Collection<Directory>>> all) {
            this.staticDirs = staticDirs; this.all = all;
        }
        public Provider<List<Collection<Directory>>> getStatic() { return staticDirs; }
        public Provider<List<Collection<Directory>>> getAll() { return all; }
    }
    /** Mirrors com.android.build.api.variant.Sources (java, kotlin and res are nullable). */
    public static class VariantSources {
        private final Directories java;
        private final Directories kotlin;
        private final Layered res;
        public VariantSources(Directories java, Directories kotlin) { this(java, kotlin, null); }
        public VariantSources(Directories java, Directories kotlin, Layered res) { this.java = java; this.kotlin = kotlin; this.res = res; }
        public Directories getJava() { return java; }
        public Directories getKotlin() { return kotlin; }
        public Layered getRes() { return res; }
    }
    /**
     * Mirrors a Variant or test Component: getName(), getSources(), getNamespace(), and for variants getUnitTest()
     * and getAndroidTest().
     */
    public static class Component {
        private final String name;
        private final VariantSources sources;
        private final Component unitTest;
        private final Component androidTest;
        private final Provider<String> namespace;
        public Component(String name, VariantSources sources, Component unitTest) { this(name, sources, unitTest, null, null); }
        public Component(String name, VariantSources sources, Component unitTest, Component androidTest, Provider<String> namespace) {
            this.name = name; this.sources = sources; this.unitTest = unitTest; this.androidTest = androidTest; this.namespace = namespace;
        }
        public String getName() { return name; }
        public VariantSources getSources() { return sources; }
        public Component getUnitTest() { return unitTest; }
        public Component getAndroidTest() { return androidTest; }
        public Provider<String> getNamespace() { return namespace; }
    }

    /** Mirrors a Variant with Variant.getProductFlavors() (dimension to flavor pairs) and Variant.getBuildType(). */
    public static class FlavoredVariant extends Component {
        private final List<kotlin.Pair<String, String>> productFlavors;
        private final String buildType;
        public FlavoredVariant(String name, List<kotlin.Pair<String, String>> productFlavors, String buildType) {
            super(name, new VariantSources(null, null), null);
            this.productFlavors = productFlavors; this.buildType = buildType;
        }
        public List<kotlin.Pair<String, String>> getProductFlavors() { return productFlavors; }
        public String getBuildType() { return buildType; }
    }

        /** A source generator registered the way SQLDelight, Wire or KSP register theirs: an output directory. */
    public abstract static class FakeSourceGenerator extends DefaultTask {
        @OutputDirectory public abstract DirectoryProperty getOutputDir();
        @TaskAction public void generate() throws java.io.IOException {
            File dir = new File(getOutputDir().get().getAsFile(), "com/example");
            dir.mkdirs();
            java.nio.file.Files.writeString(new File(dir, "Generated.kt").toPath(), "package com.example\nclass Generated\n");
        }
    }

    public static class Components {
        private final Sdk sdk;
        private final List<Action<Object>> variantActions = new java.util.ArrayList<>();
        public Components(Project project) { sdk = new Sdk(project); }
        public Sdk getSdkComponents() { return sdk; }
        // Mirrors AndroidComponentsExtension.selector() and onVariants(VariantSelector, Action) in AGP 8.x/9.x.
        public Selector selector() { return new Selector(); }
        public void onVariants(Selector selector, Action<Object> action) { variantActions.add(action); }
        void runVariantActions(Object variant) { variantActions.forEach(action -> action.execute(variant)); }
        // Mirrors AndroidComponents.getPluginVersion().getMajor() in AGP 8.8.0-alpha09.
        public Version getPluginVersion() { return new Version(); }
    }
    public static class Version { public int getMajor() { return 8; } }

    @Override public void apply(Project project) {
        Object target = isTestModule(project) ? project.findProperty("fakeTargetProjectPath") : null;
        project.getExtensions().add("android", new Android(project.getProjectDir(), target == null ? null : target.toString(),
                project.hasProperty("fakeIncludeAndroidResources"), !project.hasProperty("fakeNoResources"),
                project.hasProperty("fakeAgp8Dsl")));
        if (project.hasProperty("fakeKotlinOptions"))
            project.getExtensions().add("kotlin", new FakeKotlinExtension());
        if (!project.hasProperty("omitComponents"))
            project.getExtensions().add("androidComponents", new Components(project));
        if (project.hasProperty("fakeRJarKind")) {
            String kind = project.property("fakeRJarKind").toString();
            String folder = kind.equals("main") ? "compile_r_class_jar"
                    : "compile_and_runtime_not_namespaced_r_class_jar";
            String directory = kind.equals("main") ? "debug"
                    : kind.equals("test") ? "debugUnitTest" : "debugAndroidTest";
            String task = kind.equals("main") ? "generateDebugRFile"
                    : kind.equals("test") ? "generateDebugUnitTestStubRFile"
                    : "processDebugAndroidTestResources";
            File jar = new File(project.getLayout().getBuildDirectory().get().getAsFile(),
                    "intermediates/" + folder + "/" + directory + "/" + task + "/R.jar");
            jar.getParentFile().mkdirs();
            try { jar.createNewFile(); }
            catch (java.io.IOException error) { throw new RuntimeException(error); }
        }
        if (project.hasProperty("deferAndroidVariants")) {
            project.afterEvaluate(ignored -> registerVariants(project));
        } else {
            registerVariants(project);
        }
    }

    /** A module that applies several Android IDs (see FakeAndroidLibraryPlugin) gets each task once. */
    private static void registerOnce(Project project, String name) {
        if (!project.getTasks().getNames().contains(name)) project.getTasks().register(name);
    }

    private void registerVariants(Project project) {
        if (project.hasProperty("omitAndroidVariants")) return;
        // Mirrors TestApplicationTaskManager in AGP 8.x/9.x: a com.android.test module has one
        // component per build type and no unit-test or androidTest components.
        // -PfakeFlavors mirrors nowinandroid's :app (#2306): demo and prod flavors, a baseline-profile
        // benchmarkRelease build type, unit tests per variant and androidTest for the debug test build type only.
        // -PfakeTwoDimensions has a flavor `a` with the benchmarkRelease build type and flavors `b` x `qa` with
        // release, so only the build types tell which variant is a release build.
        // -PfakeBenchmarkFlavor has flavors fooBenchmark and bar beside the benchmarkRelease build type, so only the
        // declared flavors tell that fooBenchmarkRelease is a release build (#2340).
        ((Android) project.getExtensions().getByName("android")).flavors = project.hasProperty("fakeFlavors")
                || project.hasProperty("fakeTwoDimensions") || project.hasProperty("fakeBenchmarkFlavor");
        // -PfakeFlavorDimensions has flavor dimensions tier (full) and mode (demo), declared in the DSL (#2340);
        // -PfakeVariantFlavors has the same variants, whose flavors only the Variant API reports.
        boolean flavorDimensions = project.hasProperty("fakeFlavorDimensions") || project.hasProperty("fakeVariantFlavors");
        Android dsl = (Android) project.getExtensions().getByName("android");
        if (project.hasProperty("fakeFlavors")) dsl.productFlavors = List.of("demo", "prod");
        if (project.hasProperty("fakeTwoDimensions")) dsl.productFlavors = List.of("a", "b", "qa");
        if (project.hasProperty("fakeBenchmarkFlavor")) dsl.productFlavors = List.of("fooBenchmark", "bar");
        if (project.hasProperty("fakeFlavorDimensions")) dsl.productFlavors = List.of("full", "demo");
        if (flavorDimensions) {
            // demoDebug is no source set of fullDemoDebug: its name only contains `demo` and `debug`.
            for (String name : List.of("full", "demo", "fullDemo", "demoDebug", "fullDemoDebug")) {
                dsl.getSourceSets().extra.add(name);
                for (String prefix : List.of("test", "androidTest"))
                    dsl.getSourceSets().extra.add(prefix + Character.toUpperCase(name.charAt(0)) + name.substring(1));
            }
        }
        List<String> configurations = project.hasProperty("fakeFlavors")
                ? List.of("demoBenchmarkReleaseCompileClasspath", "demoDebugCompileClasspath", "demoReleaseCompileClasspath",
                "prodBenchmarkReleaseCompileClasspath", "prodDebugCompileClasspath", "prodReleaseCompileClasspath",
                "demoBenchmarkReleaseUnitTestCompileClasspath", "demoDebugUnitTestCompileClasspath",
                "demoReleaseUnitTestCompileClasspath", "prodBenchmarkReleaseUnitTestCompileClasspath",
                "prodDebugUnitTestCompileClasspath", "prodReleaseUnitTestCompileClasspath",
                "demoDebugAndroidTestCompileClasspath", "prodDebugAndroidTestCompileClasspath")
                : project.hasProperty("fakeTwoDimensions")
                ? List.of("aBenchmarkReleaseCompileClasspath", "bQaReleaseCompileClasspath")
                : project.hasProperty("fakeBenchmarkFlavor")
                ? List.of("barDebugCompileClasspath", "fooBenchmarkReleaseCompileClasspath")
                : flavorDimensions
                ? List.of("fullDemoDebugCompileClasspath", "fullDemoReleaseCompileClasspath",
                "fullDemoDebugUnitTestCompileClasspath", "fullDemoDebugAndroidTestCompileClasspath")
                : project.hasProperty("releaseOnly")
                ? List.of("releaseCompileClasspath")
                : isTestModule(project) ? List.of("debugCompileClasspath", "releaseCompileClasspath")
                : List.of("debugCompileClasspath", "releaseCompileClasspath",
                "stagingDebugCompileClasspath",
                "debugUnitTestCompileClasspath", "debugAndroidTestCompileClasspath",
                "stagingDebugUnitTestCompileClasspath", "stagingDebugAndroidTestCompileClasspath");
        for (String name : configurations) {
            project.getConfigurations().create(name).setCanBeResolved(true);
        }
        // Mirrors GenerateLibraryRFileTask.CreationAction.getName() and LinkApplicationAndroidResourcesTask.BaseCreationAction.getName() in AGP 8.8.0-alpha09.
        // The unit-test and androidTest R tasks mirror GenerateLibraryRFileTask.TestRuntimeStubRClassCreationAction
        // and ProcessTestManifest's resource linking in AGP 8.x.
        // Mirrors AGP 9.5.3: a library registers no processDebugResources, and only a library's unit
        // tests get an R class task of their own, the stub one, or process<Variant>UnitTestResources
        // with includeAndroidResources; an application's compile against the tested variant's R jar.
        // A library with its resources off has no R task for its production or unit-test components.
        // The DSL is read here, so a build script's android {} block counts with -PdeferAndroidVariants.
        Android android = (Android) project.getExtensions().getByName("android");
        project.getTasks().register("processDebugAndroidTestResources");
        for (String id : List.of("com.android.application", "com.android.dynamic-feature", "com.android.test")) {
            project.getPluginManager().withPlugin(id, plugin -> {
                registerOnce(project, "processDebugResources");
                registerOnce(project, "generateDebugRFile");
            });
        }
        project.getPluginManager().withPlugin("com.android.library", plugin -> {
            // -PfakeRTasksWithoutResources keeps the R tasks of a resources-off library, standing in for an AGP
            // version or plugin that registers them anyway, so a test can pin that the check does not wire them (#2059).
            if (!android.resourcesEnabled(project) && !project.hasProperty("fakeRTasksWithoutResources")) return;
            registerOnce(project, "generateDebugRFile");
            registerOnce(project, android.getTestOptions().getUnitTests().isIncludeAndroidResources()
                    ? "processDebugUnitTestResources" : "generateDebugUnitTestStubRFile");
        });
        project.getTasks().register("compileDebugKotlin", CompileKotlin.class);
        Object components = project.getExtensions().findByName("androidComponents");
        if (project.hasProperty("fakeGeneratedSources") && components instanceof Components) {
            TaskProvider<FakeSourceGenerator> generator = project.getTasks().register(
                    "generateDebugFakeSources", FakeSourceGenerator.class,
                    task -> task.getOutputDir().set(project.getLayout().getBuildDirectory().dir("generated/source/fake/debug")));
            // Like AGP's providers, these capture directories, never the Project (configuration cache).
            Directory mainJava = project.getLayout().getProjectDirectory().dir("src/main/java");
            Directory mainKotlin = project.getLayout().getProjectDirectory().dir("src/main/kotlin");
            // Shaped like AGP's flat source directories: a list property whose generated element is the
            // producer's output property, readable as a location and carrying the task dependency.
            ListProperty<Directory> main = project.getObjects().listProperty(Directory.class);
            main.add(mainJava);
            main.add(generator.flatMap(FakeSourceGenerator::getOutputDir));
            Provider<List<Directory>> kotlin = project.provider(() -> List.of(mainKotlin));
            Component unitTest = new Component("debugUnitTest", new VariantSources(null, null), null);
            // AGP runs onVariants callbacks while it creates each variant.
            ((Components) components).runVariantActions(
                    new Component("debug", new VariantSources(new Directories(main), new Directories(kotlin)), unitTest));
        }
        if (project.hasProperty("fakeVariantFlavors") && components instanceof Components) {
            for (String buildType : List.of("debug", "release")) {
                ((Components) components).runVariantActions(new FlavoredVariant(
                        "fullDemo" + Character.toUpperCase(buildType.charAt(0)) + buildType.substring(1),
                        List.of(new kotlin.Pair<>("tier", "full"), new kotlin.Pair<>("mode", "demo")), buildType));
            }
        }
        if (project.hasProperty("fakeNamespace") && components instanceof Components) {
            // -PfakeNamespace=<ns>: the namespace a convention plugin sets, which only the Variant API reports, and
            // each component's res directories as Sources.res lists them (#2131). The namespace is read when it is
            // resolved, as AGP's provider is, so a value set after the callback still counts.
            // Like AGP's providers, these capture values and directories, never the Project (configuration cache).
            String value = project.findProperty("fakeNamespace").toString();
            Property<String> namespace = project.getObjects().property(String.class);
            Directory projectDir = project.getLayout().getProjectDirectory();
            Provider<List<Collection<Directory>>> mainRes = project.provider(() -> List.of(
                    List.of(projectDir.dir("src/main/res")), List.of(projectDir.dir("src/debug/res"))));
            // A generated root mapped from a task's output, as google-services registers one: reading `all` before
            // the task runs fails, so only `static` is readable at export time.
            Provider<List<Collection<Directory>>> unreadable = project.provider(() -> {
                throw new IllegalStateException("Querying the mapped value of task ':generateDebugGoogleServicesRes' before it has completed");
            });
            Provider<List<Collection<Directory>>> testRes = project.provider(() -> List.of(
                    List.of(projectDir.dir("src/androidTest/res"))));
            Component unitTest = new Component("debugUnitTest", new VariantSources(null, null), null, null, namespace);
            Component androidTest = new Component("debugAndroidTest", new VariantSources(null, null, new Layered(testRes, testRes)),
                    null, null, namespace.map(ns -> ns + ".test"));
            ((Components) components).runVariantActions(new Component("debug",
                    new VariantSources(null, null, new Layered(mainRes, unreadable)), unitTest, androidTest, namespace));
            // Set after the callback, as a convention plugin's afterEvaluate would: the export reads the final value.
            namespace.set(value);
        }
    }
}
