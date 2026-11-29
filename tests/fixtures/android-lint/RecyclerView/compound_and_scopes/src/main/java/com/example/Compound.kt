package com.example

import android.view.View
import android.view.ViewGroup
import androidx.recyclerview.widget.RecyclerView

class CHolder(view: View) : RecyclerView.ViewHolder(view)

class AssignAdapter : RecyclerView.Adapter<CHolder>() {
    private var total = 0
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = CHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: CHolder, position: Int) {
        total = position
    }
}

class PlusAssignAdapter : RecyclerView.Adapter<CHolder>() {
    private var total = 0
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = CHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: CHolder, position: Int) {
        total += position
    }
}

class MinusAssignAdapter : RecyclerView.Adapter<CHolder>() {
    private var total = 0
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = CHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: CHolder, position: Int) {
        total -= position
    }
}

class LocalPlusAssignAdapter : RecyclerView.Adapter<CHolder>() {
    private var total = 0
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = CHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: CHolder, position: Int) {
        var x = 0
        x += position
        total = x
    }
}

// A compound assignment of another value to a copy of the position.
class CopyPlusOneAdapter : RecyclerView.Adapter<CHolder>() {
    private var total = 0
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = CHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: CHolder, position: Int) {
        var p = position
        p += 1
        total = p
    }
}
