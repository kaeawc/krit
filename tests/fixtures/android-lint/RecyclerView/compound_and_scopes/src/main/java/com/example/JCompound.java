package com.example;

import android.view.View;
import android.view.ViewGroup;
import androidx.recyclerview.widget.RecyclerView;

public class JCompound extends RecyclerView.Adapter<CHolder> {
    private int total;

    @Override
    public CHolder onCreateViewHolder(ViewGroup parent, int viewType) {
        return new CHolder(new View(parent.getContext()));
    }

    @Override
    public int getItemCount() {
        return 10;
    }

    @Override
    public void onBindViewHolder(CHolder holder, int position) {
        total += position;
    }
}

class JThisCompound extends RecyclerView.Adapter<CHolder> {
    private int total;

    @Override
    public CHolder onCreateViewHolder(ViewGroup parent, int viewType) {
        return new CHolder(new View(parent.getContext()));
    }

    @Override
    public int getItemCount() {
        return 10;
    }

    @Override
    public void onBindViewHolder(CHolder holder, int position) {
        this.total -= position;
    }
}

class JLocalCompound extends RecyclerView.Adapter<CHolder> {
    private int total;

    @Override
    public CHolder onCreateViewHolder(ViewGroup parent, int viewType) {
        return new CHolder(new View(parent.getContext()));
    }

    @Override
    public int getItemCount() {
        return 10;
    }

    @Override
    public void onBindViewHolder(CHolder holder, int position) {
        int x = 0;
        x += position;
        total = x;
    }
}

// A compound assignment of another value to a copy of the position.
class JCopyPlusOne extends RecyclerView.Adapter<CHolder> {
    private int total;

    @Override
    public CHolder onCreateViewHolder(ViewGroup parent, int viewType) {
        return new CHolder(new View(parent.getContext()));
    }

    @Override
    public int getItemCount() {
        return 10;
    }

    @Override
    public void onBindViewHolder(CHolder holder, int position) {
        int p = position;
        p += 1;
        total = p;
    }
}
