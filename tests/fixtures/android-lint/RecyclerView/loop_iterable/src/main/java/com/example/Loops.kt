package com.example

import android.view.View
import android.view.ViewGroup
import androidx.recyclerview.widget.RecyclerView

class LHolder(view: View) : RecyclerView.ViewHolder(view)

// The iterated expression is evaluated before the loop variables exist, so its anonymous object reads the bind
// parameter.
class DestructuredIterableAdapter : RecyclerView.Adapter<LHolder>() {
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = LHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: LHolder, position: Int) {
        for ((item, position) in listOf(object { fun read() = position }.read() to 0)) {
            println(item + position)
        }
    }
}

class PlainIterableAdapter : RecyclerView.Adapter<LHolder>() {
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = LHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: LHolder, position: Int) {
        for (position in listOf(object { fun read() = position }.read())) {
            println(position)
        }
    }
}

// Inside the loop body the loop variable shadows it.
class BodyAdapter : RecyclerView.Adapter<LHolder>() {
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = LHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: LHolder, position: Int) {
        for (position in listOf(1, 2)) {
            holder.itemView.setOnClickListener(object : View.OnClickListener {
                override fun onClick(v: View) {
                    println(position)
                }
            })
        }
    }
}
