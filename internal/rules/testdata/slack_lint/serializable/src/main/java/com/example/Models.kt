package com.example

import android.os.Parcelable
import java.io.Serializable

data class User(val name: String) : Serializable

object Cache : java.io.Serializable

abstract class Both : Serializable, Parcelable

interface Marker : Serializable

enum class Color : Serializable { RED }

class Failure : Exception()

class NamedFailure : Exception(), Serializable

open class ExampleBase : Serializable

class ExampleChild : ExampleBase()

class SlackSubclass : slack.model.SlackBase()

@kotlinx.serialization.Serializable
data class Dto(val id: Int)
