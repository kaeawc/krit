package com.example;

import java.util.ArrayList;
import java.util.List;

public class Registry {
    public interface Listener { void onEvent(); }

    private final List<Listener> listeners = new ArrayList<>();
    private Listener current;

    public void addListener(Listener l) { listeners.add(l); }
    public void removeListener(Listener l) { listeners.remove(l); }
    public void setCurrent(Listener l) { current = l; }
    public boolean isCurrent(Listener l) { return current == l; }
    public void run(Listener l) { l.onEvent(); }
    public void addCallback(Runnable r) {}
    public void removeCallback(Runnable r) {}
}
