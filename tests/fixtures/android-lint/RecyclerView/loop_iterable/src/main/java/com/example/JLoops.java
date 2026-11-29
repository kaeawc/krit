package com.example;

import android.view.View;
import android.view.ViewGroup;
import androidx.recyclerview.widget.RecyclerView;

// The iterated expression's anonymous class reads the bind parameter, not the loop variable.
public class JLoops extends RecyclerView.Adapter<LHolder> {
    @Override
    public LHolder onCreateViewHolder(ViewGroup parent, int viewType) {
        return new LHolder(new View(parent.getContext()));
    }

    @Override
    public int getItemCount() {
        return 10;
    }

    @Override
    public void onBindViewHolder(LHolder holder, int position) {
        for (int position2 : new int[] { new Object() { int read() { return position; } }.read() }) {
            System.out.println(position2);
        }
    }
}
