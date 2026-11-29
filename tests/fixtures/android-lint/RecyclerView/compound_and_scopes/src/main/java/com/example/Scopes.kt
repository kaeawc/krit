package com.example

import android.view.View
import android.view.ViewGroup
import androidx.recyclerview.widget.RecyclerView

class CatchAdapter : RecyclerView.Adapter<CHolder>() {
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = CHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: CHolder, position: Int) {
        holder.itemView.setOnClickListener(object : View.OnClickListener {
            override fun onClick(v: View) {
                try {
                    v.performClick()
                } catch (position: Exception) {
                    println(position)
                }
            }
        })
    }
}

class DestructuredLambdaAdapter(private val pairs: List<Pair<String, Int>>) : RecyclerView.Adapter<CHolder>() {
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = CHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: CHolder, position: Int) {
        holder.itemView.setOnClickListener(object : View.OnClickListener {
            override fun onClick(v: View) {
                pairs.forEach { (a, position) -> println(a + position) }
            }
        })
    }
}

class DestructuredForAdapter(private val pairs: List<Pair<String, Int>>) : RecyclerView.Adapter<CHolder>() {
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = CHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: CHolder, position: Int) {
        holder.itemView.setOnClickListener(object : View.OnClickListener {
            override fun onClick(v: View) {
                for ((a, position) in pairs) println(a + position)
            }
        })
    }
}

// The read after the catch block is the bind parameter's.
class AfterCatchAdapter : RecyclerView.Adapter<CHolder>() {
    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int) = CHolder(View(parent.context))
    override fun getItemCount() = 10

    override fun onBindViewHolder(holder: CHolder, position: Int) {
        holder.itemView.setOnClickListener(object : View.OnClickListener {
            override fun onClick(v: View) {
                try {
                    v.performClick()
                } catch (position: Exception) {
                    println(position)
                }
                println(position)
            }
        })
    }
}
